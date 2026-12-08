// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// aggRequest describes one FT.AGGREGATE pipeline:
//
//	FT.AGGREGATE <index> <query>
//	  [APPLY ... GROUPBY n @field ... REDUCE ...]
//	  [LOAD 3k @field AS __sort<i> ... SORTBY 2k @__sort<i> ASC|DESC ... MAX m]
//	  [LIMIT offset num]
//	  [LOAD n @field ...] [LOAD *]
//	  WITHCURSOR COUNT <page>
//
// The fields are loaded last, so only the rows that survive sorting and
// limiting are read.
type aggRequest struct {
	inputs          *managedInputLayout // private typed aggregate projection; no join-row change
	aggregateInputs bool                // direct unmanaged scalar inputs, bounded by fetched width
	unmanagedKeys   bool                // exact key-only scalar discovery; owned raw RESP frame
	meta            *tableMeta
	visibility      []snapshotIndexQuery
	index           string
	query           string
	// rowFilter keeps the documents that are rows (tableMeta.rowFilter).
	rowFilter string
	groupBy   []any     // raw APPLY/GROUPBY/REDUCE arguments
	sortBy    []sortKey // index attributes (not used with groupBy)
	limit     *[2]int64
	load      []string
	loadAll   bool // also load every HASH field (LOAD *)
	width     int  // fields per result row, to size cursor pages (0 if small)
	// hashFetch bounds discovery pages to the following wide HMGET pipeline.
	hashFetch bool
	// listLengths captures cardinalities of explicitly requested array reducers.
	listLengths    map[string]string
	distinctChecks []distinctCheck
}

// pageRows returns the cursor page size.
func (r *aggRequest) pageRows() int {
	if r.hashFetch {
		if r.aggregateInputs && r.meta != nil && r.meta.Unmanaged {
			return unmanagedAggregatePageRows(r.width - 1)
		}
		return wideFetchChunk
	}
	return max(1000, min(cursorCount, pageValues/max(r.width, 1)))
}

// Key discovery amortizes cursor/lease checks without retaining unbounded
// source values. Native fetches still use 1,000-command/1MiB request chunks;
// fetched field count keeps the page near the existing value-count target.
func unmanagedAggregatePageRows(fields int) int {
	return min(32*pipelineChunk, max(1, pageValues/max(fields+1, 1)))
}

type sortKey struct {
	field string
	desc  bool
}

// aggRow is one result row: field name -> raw string value. Fields that are
// missing from the HASH (SQL NULL) are absent from the map.
type aggRow map[string]string

func (r *aggRequest) args(maxRows int64) []any {
	args := []any{"FT.AGGREGATE", r.index, r.query}
	if r.rowFilter != "" {
		args = append(args, "LOAD", 1, "@__key", "FILTER", r.rowFilter)
	}
	args = append(args, r.groupBy...)
	if len(r.sortBy) > 0 {
		// Sort on copies of the keys. LOAD * replaces the fields with their
		// HASH strings, and a cluster coordinator merges the shards' sorted
		// results on those values, which would compare numbers as strings.
		args = append(args, "LOAD", 3*len(r.sortBy))
		for i, k := range r.sortBy {
			args = append(args, "@"+k.field, "AS", sortAlias(i))
		}
		args = append(args, "SORTBY", 2*len(r.sortBy))
		for i, k := range r.sortBy {
			dir := "ASC"
			if k.desc {
				dir = "DESC"
			}
			args = append(args, "@"+sortAlias(i), dir)
		}
		args = append(args, "MAX", max(maxRows, 1))
	}
	if r.limit != nil {
		args = append(args, "LIMIT", r.limit[0], r.limit[1])
	}
	if len(r.load) > 0 {
		args = append(args, "LOAD", len(r.load))
		for _, f := range r.load {
			args = append(args, "@"+f)
		}
	}
	if r.loadAll {
		args = append(args, "LOAD", "*")
	}
	args = append(args, "TIMEOUT", 0, "WITHCURSOR", "COUNT", r.pageRows(), "DIALECT", 2)
	return args
}

func sortAlias(i int) string { return fmt.Sprintf("__sort%d", i) }

// countMatches returns the number of documents matching the query.
func (s *store) countMatches(ctx context.Context, index, query string) (int64, error) {
	reply, err := s.searchDo(ctx, index, "FT.SEARCH", index, query, "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2).Result()
	if err != nil {
		return 0, wrapRedis(err, "FT.SEARCH failed")
	}
	if s.snapshots && snapshotReplyWarning(reply) {
		return 0, errorf(adbc.StatusIO, "snapshot search returned a partial-result warning")
	}
	return parseSearchCount(reply)
}

// parseSearchCount reads an FT.SEARCH LIMIT 0 0 reply. RESP2 returns
// [count], while RESP3 returns a map with total_results.
func parseSearchCount(reply any) (int64, error) {
	var count any
	if arr, ok := reply.([]any); ok {
		if len(arr) == 0 {
			return 0, errorf(adbc.StatusInternal, "unexpected FT.SEARCH reply %T", reply)
		}
		count = arr[0]
	} else if fields, ok := redisReplyMap(reply); ok {
		count = fields["total_results"]
	} else {
		return 0, errorf(adbc.StatusInternal, "unexpected FT.SEARCH reply %T", reply)
	}
	n, ok := redisReplyInt64(count)
	if !ok {
		return 0, errorf(adbc.StatusInternal, "unexpected FT.SEARCH count %T", count)
	}
	return n, nil
}

// aggregate runs the pipeline and reads every cursor page.
func (s *store) aggregate(ctx context.Context, req *aggRequest) ([]aggRow, error) {
	c, err := s.openAggregate(ctx, req)
	if err != nil {
		return nil, err
	}
	defer c.close(ctx)
	var rows []aggRow
	for {
		page, err := c.next(ctx)
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
	}
}

// aggCursor reads the results of an FT.AGGREGATE pipeline a cursor page at
// a time. The cursor lives on the node that ran the query, so every page is
// read through the same connection. Redis deletes a cursor left unread for
// its idle time (300 seconds by default).
type aggCursor struct {
	inputs     *managedInputLayout
	inputPage  *managedInputPage
	inputCells []managedInputCell
	rawManaged bool
	rawFrame   *bytes.Buffer
	keyOnly    bool
	firstKeys  []string
	sources    []aggRequest
	child      *aggCursor
	source     int
	snapshot   bool
	store      *store
	node       searchConn
	index      string
	count      int
	bounded    *rangeReader
	// first is the page the pipeline returned, until next returns it.
	first   []aggRow
	pending bool
	// cursor is 0 once every page has been read, or the cursor deleted.
	cursor      int64
	listLengths map[string]string
}

// openAggregate runs the pipeline and reads its first page.
func (s *store) openAggregate(ctx context.Context, req *aggRequest) (*aggCursor, error) {
	if req.visibility != nil {
		sources := make([]aggRequest, 0, len(req.visibility))
		for _, query := range req.visibility {
			copy := *req
			copy.visibility = nil
			copy.index, copy.query, copy.rowFilter = query.segment.Index, andSnapshotQuery(req.query, query.query), query.rowFilter
			sources = append(sources, copy)
		}
		return &aggCursor{store: s, sources: sources, inputs: req.inputs}, nil
	}
	if s.flex {
		return s.openRangeReader(ctx, req)
	}
	maxRows := int64(0)
	if len(req.sortBy) > 0 {
		if req.limit != nil {
			maxRows = req.limit[0] + req.limit[1]
		} else {
			n, err := s.countMatches(ctx, req.index, req.query)
			if err != nil {
				return nil, err
			}
			if n == 0 && len(req.groupBy) == 0 {
				return &aggCursor{}, nil
			}
			maxRows = n
		}
	}
	node, err := s.search(ctx, req.index)
	if err != nil {
		return nil, err
	}
	if req.unmanagedKeys {
		raw, err := node.raw(ctx, req.args(maxRows)...)
		if err != nil {
			return nil, wrapRedis(err, "FT.AGGREGATE failed")
		}
		c := &aggCursor{store: s, snapshot: s.snapshots, node: node, index: req.index, count: req.pageRows(), pending: true, keyOnly: true}
		var warning bool
		c.firstKeys, c.cursor, warning, err = parseUnmanagedKeyCursor(raw)
		if err == nil && c.snapshot && warning {
			err = errorf(adbc.StatusIO, "snapshot aggregation returned a partial-result warning")
		}
		if err != nil {
			c.close(ctx)
			return nil, err
		}
		return c, nil
	}
	if req.managedRawReply() {
		c := &aggCursor{store: s, snapshot: s.snapshots, node: node, index: req.index, count: req.pageRows(), pending: true, rawManaged: true, listLengths: req.listLengths, inputs: req.inputs}
		defer c.releaseRawFrame()
		raw, err := c.readRawFrame(ctx, req.args(maxRows)...)
		if err != nil {
			c.close(ctx)
			return nil, wrapRedis(err, "FT.AGGREGATE failed")
		}

		var warning bool
		if c.inputs != nil {
			c.inputPage, c.cursor, warning, err = parseManagedInputCursor(raw, c.inputs, nil)
			if c.inputPage != nil {
				c.inputPage.owner = c
			}
		} else {
			c.first, c.cursor, warning, err = parseManagedRawCursor(raw, c.listLengths)
		}
		if err == nil && c.snapshot && warning {
			err = errorf(adbc.StatusIO, "snapshot aggregation returned a partial-result warning")
		}
		if err != nil {
			c.close(ctx)
			return nil, err
		}
		return c, nil
	}
	reply, err := node.Do(ctx, req.args(maxRows)...).Result()
	if err != nil {
		return nil, wrapRedis(err, "FT.AGGREGATE failed")
	}
	c := &aggCursor{store: s, snapshot: s.snapshots, node: node, index: req.index, count: req.pageRows(), pending: true, listLengths: req.listLengths}
	if c.first, c.cursor, err = parseCursorReplyLists(reply, c.listLengths); err != nil {
		c.close(ctx)
		return nil, err
	}
	if c.snapshot && snapshotReplyWarning(reply) {
		c.close(ctx)
		return nil, errorf(adbc.StatusIO, "snapshot aggregation returned a partial-result warning")
	}
	return c, nil
}

// next returns the next page of rows, or io.EOF after the last one. The
// cursor is deleted when next fails.
func (c *aggCursor) next(ctx context.Context) ([]aggRow, error) {
	if c.inputs != nil {
		return nil, errorf(adbc.StatusInvalidState, "typed cursor requires aggregate input consumption")
	}
	if c.keyOnly {
		return nil, errorf(adbc.StatusInvalidState, "key-only cursor requires native key consumption")
	}
	if c.sources != nil {
		for c.source < len(c.sources) {
			if err := cancelled(ctx); err != nil {
				c.close(ctx)
				return nil, err
			}
			if c.child == nil {
				child, err := c.store.openAggregate(ctx, &c.sources[c.source])
				if err != nil {
					c.close(ctx)
					return nil, err
				}
				c.child = child
			}
			page, err := c.child.next(ctx)
			if errors.Is(err, io.EOF) {
				c.child.close(ctx)
				c.child = nil
				c.source++
				continue
			}
			if err != nil {
				c.close(ctx)
			}
			return page, err
		}
		return nil, io.EOF
	}
	if c.bounded != nil {
		return c.bounded.next(ctx)
	}
	if c.pending {
		c.pending = false
		page := c.first
		c.first = nil
		return page, nil
	}
	if c.cursor == 0 {
		return nil, io.EOF
	}
	if c.rawManaged {
		return c.nextManagedRaw(ctx)
	}
	reply, err := c.node.Do(ctx, "FT.CURSOR", "READ", c.index, c.cursor, "COUNT", c.count).Result()
	if err != nil {
		c.close(ctx)
		if strings.Contains(err.Error(), "Cursor not found") {
			return nil, errorf(adbc.StatusIO, "the query's cursor expired: Redis deletes a cursor that isn't "+
				"read for its idle time (300 seconds by default). Read results sooner, or set %s=false", OptionStringStreamResults)
		}
		return nil, wrapRedis(err, "FT.CURSOR READ failed")
	}
	page, cursor, err := parseCursorReplyLists(reply, c.listLengths)
	c.cursor = cursor
	if err == nil && c.snapshot && snapshotReplyWarning(reply) {
		err = errorf(adbc.StatusIO, "snapshot cursor returned a partial-result warning")
	}
	if err != nil {
		c.close(ctx)
		return nil, err
	}
	return page, nil
}

const cursorCleanupTimeout = time.Second

// close deletes the cursor if it is still open. It runs even when ctx is
// cancelled, so that the cursor doesn't stay on the server until it
// expires. Cleanup is best effort and bounded independently of user-configured
// read timeouts: a missing DEL reply must not hang cancellation or Release.
func (c *aggCursor) close(ctx context.Context) {
	if c.child != nil {
		c.child.close(ctx)
		c.child = nil
	}
	if c.sources != nil {
		c.source = len(c.sources)
	}
	if c.bounded != nil {
		c.bounded.closed = true
		c.bounded.ranges = nil
	}
	if c.cursor != 0 {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cursorCleanupTimeout)
		defer cancel()
		node := c.node
		if transport, _ := ctx.Value(transportContextKey{}).(*executionTransport); transport != nil && c.store == transport.owner {
			// The cursor outlives an interrupted execution socket. Use the
			// independent maintenance pool for deletion, never replay READ.
			cleanup = context.WithValue(cleanup, transportContextKey{}, (*executionTransport)(nil))
			if maintenance, err := c.store.search(cleanup, c.index); err == nil {
				original, originalOK := c.node.c.(*goredis.Client)
				replacement, replacementOK := maintenance.c.(*goredis.Client)
				// Cursor IDs belong to their original coordinator. A routing
				// change must not delete an unrelated cursor on another node.
				if originalOK && replacementOK && original.Options().Addr == replacement.Options().Addr {
					node = maintenance
				}
			}
		}
		_ = node.Do(cleanup, "FT.CURSOR", "DEL", c.index, c.cursor).Err()
		c.cursor = 0
	}
	c.pending, c.first = false, nil
	c.firstKeys = nil
	c.inputPage, c.inputCells = nil, nil
	c.rawFrame = nil
}

// parseCursorReply parses a WITHCURSOR reply. The outer reply is
// [results, cursor] in both protocols; results is [total, row...] in RESP2
// and the FT.AGGREGATE result map in RESP3. The cursor id is 0 when the last
// page has been read.
func parseCursorReply(reply any) ([]aggRow, int64, error) {
	return parseCursorReplyLists(reply, nil)
}

func parseCursorReplyLists(reply any, listLengths map[string]string) ([]aggRow, int64, error) {
	outer, ok := reply.([]any)
	if !ok || len(outer) != 2 {
		return nil, 0, errorf(adbc.StatusInternal, "unexpected FT.AGGREGATE reply %T", reply)
	}
	cursor, ok := redisReplyInt64(outer[1])
	if !ok {
		return nil, 0, errorf(adbc.StatusInternal, "unexpected cursor id %T", outer[1])
	}
	// From here on, an error comes with the cursor, so that it can be
	// deleted.
	results, ok := aggregateReplyRows(outer[0])
	if !ok {
		return nil, cursor, errorf(adbc.StatusInternal, "unexpected FT.AGGREGATE results %T", outer[0])
	}
	rows := make([]aggRow, 0, len(results))
	directLists := true
	for key, alias := range listLengths {
		if key != alias {
			directLists = false
			break
		}
	}
	for _, result := range results {
		if directLists {
			var row aggRow
			var ok bool
			if len(listLengths) == 0 {
				row, ok = parseAggregateRow(result)
			} else {
				row, ok = parseAggregateRowLists(result, listLengths)
			}
			if !ok {
				return nil, cursor, errorf(adbc.StatusInternal, "unexpected FT.AGGREGATE row %T", result)
			}
			rows = append(rows, row)
			continue
		}
		fields, ok := aggregateReplyFields(result)
		if !ok {
			return nil, cursor, errorf(adbc.StatusInternal, "unexpected FT.AGGREGATE row %T", result)
		}
		row := make(aggRow, len(fields))
		for k, value := range fields {
			switch v := value.(type) {
			case string:
				row[k] = v
			case []byte:
				row[k] = string(v)
			case []any:
				if alias, ok := listLengths[k]; ok {
					row[alias] = strconv.Itoa(len(v))
				}
			case int64:
				row[k] = fmt.Sprint(v)
			case int, float64, float32:
				row[k] = fmt.Sprint(v)
			}
		}
		rows = append(rows, row)
	}
	return rows, cursor, nil
}

// parseAggregateRow copies directly from go-redis's reply containers into the
// owned raw row. RESP3 previously normalized both wrapper and attribute maps;
// RESP2 normalized its pairs into another map before making the same copy.
// Nonidentity list aliases retain generic normalization above.
func parseAggregateRow(reply any) (aggRow, bool) {
	if pairs, ok := reply.([]any); ok {
		row := make(aggRow, len(pairs)/2)
		for i := 0; i+1 < len(pairs); i += 2 {
			if key, ok := pairs[i].(string); ok {
				setAggregateField(row, key, pairs[i+1])
			}
		}
		return row, true
	}
	attributes, ok := redisMapField(reply, "extra_attributes")
	if !ok {
		return nil, false
	}
	switch fields := attributes.(type) {
	case map[string]any:
		row := make(aggRow, len(fields))
		for key, value := range fields {
			setAggregateField(row, key, value)
		}
		return row, true
	case map[any]any:
		row := make(aggRow, len(fields))
		for key, value := range fields {
			if key, ok := key.(string); ok {
				setAggregateField(row, key, value)
			}
		}
		return row, true
	default:
		return nil, false
	}
}

// Identity list aliases (as used by exact DISTINCT verification) can copy
// cardinalities straight from owned RESP containers. Nonidentity aliases keep
// legacy normalization so alias collisions and duplicate-name rules are intact.
func parseAggregateRowLists(reply any, lists map[string]string) (aggRow, bool) {
	if pairs, ok := reply.([]any); ok {
		row := make(aggRow, len(pairs)/2)
		for i := 0; i+1 < len(pairs); i += 2 {
			if key, ok := pairs[i].(string); ok {
				setAggregateListField(row, key, pairs[i+1], lists)
			}
		}
		return row, true
	}
	attributes, ok := redisMapField(reply, "extra_attributes")
	if !ok {
		return nil, false
	}
	switch fields := attributes.(type) {
	case map[string]any:
		row := make(aggRow, len(fields))
		for key, value := range fields {
			setAggregateListField(row, key, value, lists)
		}
		return row, true
	case map[any]any:
		row := make(aggRow, len(fields))
		for key, value := range fields {
			if key, ok := key.(string); ok {
				setAggregateListField(row, key, value, lists)
			}
		}
		return row, true
	default:
		return nil, false
	}
}

func setAggregateListField(row aggRow, key string, value any, lists map[string]string) {
	if values, ok := value.([]any); ok {
		if alias, requested := lists[key]; requested && alias == key {
			row[key] = strconv.Itoa(len(values))
			return
		}
	}
	setAggregateField(row, key, value)
}

func setAggregateField(row aggRow, key string, value any) {
	switch v := value.(type) {
	case string:
		row[key] = v
	case []byte:
		row[key] = string(v) // own the bytes; never borrow a reply buffer
	case int64:
		row[key] = strconv.FormatInt(v, 10)
	case int, float64, float32:
		row[key] = fmt.Sprint(v)
	default:
		// RESP2 duplicate names are last-wins, even when the final value is
		// unsupported/NULL and therefore absent from the normalized raw row.
		delete(row, key)
	}
}

// redisMapField looks up a known string key without normalizing an entire
// RESP3 map. Its bool describes the container, matching redisReplyMap.
func redisMapField(reply any, key string) (any, bool) {
	switch fields := reply.(type) {
	case map[string]any:
		return fields[key], true
	case map[any]any:
		return fields[key], true
	default:
		return nil, false
	}
}

// aggregateReplyRows returns the raw rows from an FT.AGGREGATE result.
func aggregateReplyRows(reply any) ([]any, bool) {
	if list, ok := reply.([]any); ok { // RESP2: count, row, ...
		if len(list) == 0 {
			return nil, true
		}
		return list[1:], true
	}
	result, ok := redisMapField(reply, "results") // RESP3
	if !ok {
		return nil, false
	}
	rows, ok := result.([]any)
	return rows, ok
}

// aggregateReplyFields returns one aggregate row's fields. RESP2 represents
// a row as an alternating list; RESP3 nests them in extra_attributes.
func aggregateReplyFields(reply any) (map[string]any, bool) {
	if list, ok := reply.([]any); ok {
		return redisReplyFields(list)
	}
	row, ok := redisReplyMap(reply)
	if !ok {
		return nil, false
	}
	return redisReplyMap(row["extra_attributes"])
}
