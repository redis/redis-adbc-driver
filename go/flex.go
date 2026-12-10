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
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
)

func (s *store) flexEnabled() bool { return s != nil && s.flex }

// flexRowCallBytes is the Flex ceiling for one row-carrying Redis Function
// call's keys and arguments. Search on Flex refuses a call whose keys and
// arguments, plus the Lua heap already in use, exceed about 57.5 MiB ("keys and
// arguments would exceed Lua memory limit"); RAM databases accept 64 MiB. The
// heap can still hold the previous call's arguments (back-to-back 30 MiB calls
// were refused), so two calls at the ceiling must fit together, with margin.
const flexRowCallBytes = 24 << 20

// rowCallBytes is the largest single-row Redis Function call this mode sends.
// Flex mode refuses a larger call before sending it, so a row is either within
// the ceiling or never reaches Redis; there is no uncertain outcome to resolve.
func (s *store) rowCallBytes() int {
	if s.flexEnabled() {
		return flexRowCallBytes
	}
	return snapshotMaxBytes
}

// functionArgBytes counts a Redis Function call's keys and arguments as the
// server does: the bytes of each value, without RESP framing.
func functionArgBytes(values []any) int {
	n := 0
	for _, value := range values {
		switch v := value.(type) {
		case string:
			n += len(v)
		case []byte:
			n += len(v)
		default:
			n += len(fmt.Sprint(v))
		}
	}
	return n
}

// Published Flex snapshots use exact directories even for a single baseline.
func (s *store) flexSnapshotTable(meta *tableMeta) bool {
	return s.flexEnabled() && s.snapshots && snapshotDataID(meta.prefix()) != ""
}

// flexUnsupported is Flex mode's refusal of operation: NotImplemented with
// SQLSTATE 0A000 (feature_not_supported), like the driver's other
// unsupported features, so that a client can branch on the SQLSTATE.
func flexUnsupported(operation string) error {
	return stateErrorf(stateFeatureNotSupported, "Flex mode does not support %s", operation)
}

// flexTableRequired refuses a plain-index table, which only Flex mode
// creates, on a connection in default mode.
func (s *store) flexTableRequired(meta *tableMeta) error {
	hint := ""
	if s.flexUndecided {
		hint = "; this connection's Flex detection was inconclusive, so it uses default mode (a user who may not create and drop the detection index must set the option)"
	}
	return errorf(adbc.StatusNotImplemented, "table %s was created in Flex mode: plain-index tables require adbc.redis.flex=true%s", qualifiedName(meta.Schema, meta.Name), hint)
}

// Resource, permission and transport errors are not evidence that a feature
// is absent. Preserve their ordinary I/O diagnostic instead of advertising a
// false capability rejection.
func flexProbeError(err error, capability string) error {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "not supported") || strings.Contains(message, "unsupported") || strings.Contains(message, "unknown command") {
		return errorf(adbc.StatusNotImplemented, "Flex requires %s: %v", capability, err)
	}
	return wrapRedis(err, "Flex capability probe failed")
}

// flexDetection is the outcome of one detectSearchOnFlex probe.
type flexDetection int

const (
	// flexUndecided: the server refused the probe for another reason, such
	// as a permission. The connection keeps default mode; nothing is cached.
	flexUndecided flexDetection = iota
	flexNotDetected
	flexDetected
)

// flexDiskRefusal is in Search on Flex's reply to a SORTABLE field.
const flexDiskRefusal = "Disk index does not support"

// flexProbeName is a new probe index name; the probe's key prefix is the
// name followed by ":". Both are under adbc:, which the documented driver
// user's key pattern covers, and outside every driver storage namespace.
func flexProbeName() string { return flexProbePrefix + uuid.NewString() }

// flexProbePermissionLua reports whether the caller may create the detection
// index and drop it again, without running either command or writing the ACL
// log. The user must also be able to read the probe's keys, so it checks
// read access to the prefix.
const flexProbePermissionLua = `return (redis.acl_check_cmd('FT.CREATE',ARGV[1],'ON','HASH','PREFIX','1',ARGV[2],'SCHEMA','n','NUMERIC','SORTABLE') and redis.acl_check_cmd('FT.DROPINDEX',ARGV[1]) and redis.acl_check_cmd('HGETALL',ARGV[2])) and 1 or 0`

// detectSearchOnFlex tells Search on Flex (disk indexes) from RAM Search for
// adbc.redis.flex=auto. Read-only commands reply identically on both, so it
// creates an empty, uniquely named index with a SORTABLE field, which only
// disk indexes refuse. At the shard's disk-index cap Search on disk refuses
// every new index with SEARCH_DISK_CREATION instead, which only disk-index
// creation returns, so that reply detects Flex too (#862). A caller without
// permission to create and drop that index keeps default mode, and nothing
// is sent that its ACL would refuse. The command is sent once and never
// replayed. Only a direct native reply decides; an index that was or may
// have been created is dropped. It does not detect Flex storage itself: a
// Flex database whose Search keeps RAM indexes accepts the field and keeps
// default mode.
func (s *store) detectSearchOnFlex(ctx context.Context) (flexDetection, error) {
	name := flexProbeName()
	prefix := name + ":"
	permitted, err := s.searchDo(ctx, name, append(newReadOnlyRedisFunction(flexProbePermissionLua).Args(0), name, prefix)...).Int()
	if err != nil {
		// Nothing was created, and the check is not resent.
		return flexUndecided, errorf(adbc.StatusIO, "Flex detection permission check for %s failed: %v", name, err)
	}
	if permitted != 1 {
		return flexUndecided, nil
	}
	err = s.searchDo(ctx, name, "FT.CREATE", name, "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA", "n", "NUMERIC", "SORTABLE").Err()
	drop := func() error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.searchDo(cleanup, name, "FT.DROPINDEX", name).Err()
	}
	if err == nil {
		if dropErr := drop(); dropErr != nil {
			return flexUndecided, errorf(adbc.StatusIO, "dropping the Flex detection index %s failed: %v", name, dropErr)
		}
		return flexNotDetected, nil
	}
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		// A wrapped or joined reply, or a transport or context error: the
		// index may exist. Drop it once; never resend the FT.CREATE.
		dropErr := drop()
		return flexUndecided, errorf(adbc.StatusIO, "Flex detection (FT.CREATE %s) had an unknown outcome: %v; dropping the index: %v", name, err, dropErr)
	}
	if strings.Contains(native.Error(), flexDiskRefusal) || isSearchDiskCreation(err) {
		return flexDetected, nil
	}
	return flexUndecided, nil
}

// flexCapabilityPermissionLua reports whether the caller may run Flex mode's
// capability probe, without running any of its commands or writing the ACL
// log. ARGV holds the probe index, its key prefix, its one key, and then the
// FT.CREATE arguments after the command name.
const flexCapabilityPermissionLua = `local c=redis.acl_check_cmd;return (c('FT.CREATE',unpack(ARGV,4)) and c('HSET',ARGV[3],'n','10') and c('FT.SEARCH',ARGV[1],'@n:[10 10]') and c('HMGET',ARGV[3],'n') and c('DEL',ARGV[3]) and c('FT.DROPINDEX',ARGV[1]) and c('HGETALL',ARGV[2])) and 1 or 0`

// flexProbe is the outcome of configureSearch's capability probe.
type flexProbe int

const (
	// flexProbeNone: default mode, which has no probe.
	flexProbeNone flexProbe = iota
	// flexProbePassed: Flex mode; the probe ran and passed.
	flexProbePassed
	// flexProbeNotPermitted: Flex mode without the probe, which this user
	// may not run.
	flexProbeNotPermitted
	// flexProbeIndexCap: Flex mode without the probe, because Search on disk
	// refused its index with a direct SEARCH_DISK_CREATION reply: the shard
	// is at its disk-index cap (#862). The connection can still drop tables
	// and reclaim indexes to free room.
	flexProbeIndexCap
)

// configureSearch selects Flex mode when flex is set. It first probes the
// exact plain schema that Flex mode uses: it creates a plain index, writes,
// searches, reads and deletes one HASH, and drops the index. Probe objects
// have unique names and are removed before metadata initialization. A user
// who may not run the probe, such as a read-only user, gets Flex mode without
// it, and nothing is sent that its ACL would refuse. So does a connection
// whose probe index Search on disk refuses at the shard's disk-index cap:
// that direct reply already shows Search on disk, and nothing was created.
func (s *store) configureSearch(ctx context.Context, flex bool) (flexProbe, error) {
	if !flex {
		return flexProbeNone, nil
	}
	name := flexProbeName()
	meta := &tableMeta{IndexName: name, KeyPrefix: name + ":", PlainIndex: true,
		Columns: []columnMeta{{Name: "n", Type: typeInt64, Indexed: true, PlainIndex: true}, {Name: "s", Type: typeString, Indexed: true, PlainIndex: true}}}
	key := meta.prefix() + "1"
	create := indexCreateArgs(meta)
	check := append(newReadOnlyRedisFunction(flexCapabilityPermissionLua).Args(0), name, meta.prefix(), key)
	permitted, err := s.searchDo(ctx, name, append(check, create[1:]...)...).Int()
	if err != nil {
		// Nothing was created, and the check is not resent. A stopped caller
		// gets the stop (CANCELLED/TIMEOUT, 57014).
		if _, stopped := ctxStatus(err); stopped {
			return flexProbeNone, wrapRedis(err, "Flex capability probe permission check for "+name+" stopped")
		}
		return flexProbeNone, errorf(adbc.StatusIO, "Flex capability probe permission check for %s failed: %v", name, err)
	}
	if permitted != 1 {
		s.flex = true
		return flexProbeNotPermitted, nil
	}
	return s.probeFlexCapabilities(ctx, meta, key, create)
}

// probeFlexCapabilities runs configureSearch's probe once.
func (s *store) probeFlexCapabilities(ctx context.Context, meta *tableMeta, key string, create []any) (probe flexProbe, resultErr error) {
	name := meta.index()
	if err := s.searchDo(ctx, name, create...).Err(); err != nil {
		if isSearchDiskCreation(err) {
			s.flex = true
			return flexProbeIndexCap, nil
		}
		return flexProbeNone, flexProbeError(err, "plain NUMERIC and TAG indexes")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		delErr := s.redis(cleanup).Del(cleanup, key).Err()
		dropErr := s.searchDo(cleanup, name, "FT.DROPINDEX", name).Err()
		if resultErr == nil && (delErr != nil || dropErr != nil) {
			resultErr = errorf(adbc.StatusIO, "Flex probe cleanup failed: %v", errors.Join(delErr, dropErr))
		}
	}()
	if err := s.redis(ctx).HSet(ctx, key, rowIDField, "1", "n", "10", "s", "hello").Err(); err != nil {
		return flexProbeNone, wrapRedis(err, "Flex capability probe write failed")
	}
	// Index visibility can lag a write. Do not pass a connection on an empty reply.
	for attempt := 0; attempt < 100; attempt++ {
		reply, err := s.searchDo(ctx, name, "FT.SEARCH", name, "@n:[10 10]", "NOCONTENT", "LIMIT", 0, 2, "TIMEOUT", 0, "DIALECT", 2).Result()
		if err != nil {
			return flexProbeNone, flexProbeError(err, "bounded numeric Search reads")
		}
		count, keys, err := parseBoundedSearch(reply)
		if err != nil {
			return flexProbeNone, err
		}
		if count == 1 && len(keys) == 1 && keys[0] == key {
			rows, err := s.fetchRows(ctx, keys, []string{"n", "s"})
			if err != nil {
				return flexProbeNone, err
			}
			if len(rows) != 1 || rows[0]["n"] != "10" || rows[0]["s"] != "hello" {
				return flexProbeNone, flexUnsupported("HASH field retrieval on this deployment")
			}
			s.flex = true
			return flexProbePassed, nil
		}
		select {
		case <-ctx.Done():
			return flexProbeNone, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return flexProbeNone, errorf(adbc.StatusIO, "Flex capability probe did not become visible in Search")
}

func (s *store) dropEmptyIndex(ctx context.Context, index string) error {
	args := []any{"FT.DROPINDEX", index}
	if !s.flex {
		args = append(args, "DD")
	}
	return s.searchDo(ctx, index, args...).Err()
}

// dropOwnedIndex removes an exclusively driver-owned physical generation.
// Plain Flex indexes cannot use DD. Keep canonical row/key ownership checks
// when cleaning their permanently reserved prefix, including interrupted moves.
func (s *store) dropOwnedIndex(ctx context.Context, index, prefix string, plain bool) error {
	args := []any{"FT.DROPINDEX", index}
	if !plain {
		args = append(args, "DD")
	}
	if err := s.searchDo(ctx, index, args...).Err(); err != nil && !isUnknownIndex(err) {
		return err
	}
	if plain {
		return s.deleteFlexRows(ctx, &tableMeta{KeyPrefix: prefix, IndexName: index, PlainIndex: true})
	}
	return nil
}

// deleteFlexRows only visits the permanently reserved driver-owned prefix.
// It never runs on adopted HASHes, including nested application collections.
func (s *store) deleteFlexRows(ctx context.Context, meta *tableMeta) error {
	if meta.Adopted || meta.KeyRows || meta.AppIndex || meta.Foreign {
		return flexUnsupported("deletion of application data")
	}
	ks, err := (&hashConn{client: s.redis(ctx)}).scanKeys(ctx, meta.prefix(), "hash")
	if err != nil {
		return err
	}
	for {
		if err := cancelled(ctx); err != nil {
			return err
		}
		keys, done, err := ks.next(ctx)
		if err != nil {
			return err
		}
		for start := 0; start < len(keys); start += pipelineChunk {
			chunk := keys[start:min(start+pipelineChunk, len(keys))]
			rows, err := s.fetchRows(ctx, chunk, nil)
			if err != nil {
				return err
			}
			pipe := s.redis(ctx).Pipeline()
			for i, key := range chunk {
				text := strings.TrimPrefix(key, meta.prefix())
				id, err := strconv.ParseInt(text, 10, 64)
				if err == nil && id > 0 && strconv.FormatInt(id, 10) == text && rows[i] != nil && rows[i][rowIDField] == text {
					pipe.Del(ctx, key)
				}
			}
			if _, err := pipe.Exec(ctx); err != nil {
				return wrapRedis(err, "deleting Flex rows failed")
			}
		}
		if done {
			return nil
		}
	}
}

// Match the existing aggregate page ceiling. Wide requests retain their
// width-derived limit; server caps can lower it further. Full or incomplete
// replies still split before emission, independently of this performance bound.
const flexRangeMaxRows = 10000

type idRange struct{ lo, hi int64 }
type rangeReader struct {
	store  *store
	req    *aggRequest
	ranges []idRange // depth-first, low IDs first; at most 54 pending ranges
	page   int
	closed bool
}

func (s *store) openRangeReader(ctx context.Context, req *aggRequest) (*aggCursor, error) {
	meta := req.meta
	if meta == nil || meta.Adopted || meta.KeyRows || len(req.groupBy) > 0 || len(req.sortBy) > 0 || req.limit != nil || req.rowFilter != "" {
		return nil, flexUnsupported("unbounded server pipelines or adopted indexes")
	}
	last, err := s.rowSequence(ctx, meta)
	if err != nil && !errors.Is(err, goredis.Nil) {
		return nil, wrapRedis(err, "reading Flex row-ID boundary failed")
	}
	if last < 0 || last > exactDoubleLimit {
		return nil, flexUnsupported("row IDs beyond 2^53")
	}
	caps := s.paginationCaps(ctx, meta.index())
	page := min(req.pageRows(), flexRangeMaxRows)
	if caps[0] > 0 {
		page = min(page, int(caps[0]))
	}
	r := &rangeReader{store: s, req: req, page: max(1, page)}
	if last > 0 {
		r.ranges = []idRange{{1, last}}
	}
	return &aggCursor{bounded: r}, nil
}

func (r *rangeReader) next(ctx context.Context) (pageRows []aggRow, resultErr error) {
	defer func() {
		if resultErr != nil {
			r.closed = true
			r.ranges = nil
		}
	}()
	for !r.closed && len(r.ranges) > 0 {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		i := len(r.ranges) - 1
		span := r.ranges[i]
		r.ranges = r.ranges[:i]
		query := fmt.Sprintf("@%s:[%d %d]", rowIDField, span.lo, span.hi)
		if r.req.query != "" && r.req.query != "*" {
			query = "(" + r.req.query + ") " + query
		}
		reply, err := r.store.searchDo(ctx, r.req.index, "FT.SEARCH", r.req.index, query, "NOCONTENT", "LIMIT", 0, r.page, "TIMEOUT", 0, "DIALECT", 2).Result()
		if err != nil {
			return nil, wrapRedis(err, "bounded Flex read failed")
		}
		count, keys, err := parseBoundedSearch(reply)
		if err != nil {
			return nil, err
		}
		// Full pages are split even if a server caps its reported count. Never
		// use offsets, and never emit rows from a range that must be retried.
		if count != int64(len(keys)) || len(keys) >= r.page && span.lo < span.hi {
			if span.lo == span.hi {
				return nil, errorf(adbc.StatusIO, "incomplete Flex singleton range; query aborted")
			}
			mid := span.lo + (span.hi-span.lo)/2
			r.ranges = append(r.ranges, idRange{mid + 1, span.hi}, idRange{span.lo, mid})
			continue
		}
		seen := map[string]bool{}
		ids := make(map[string]int64, len(keys))
		for _, key := range keys {
			text, ok := strings.CutPrefix(key, r.req.meta.prefix())
			id, err := strconv.ParseInt(text, 10, 64)
			if !ok || err != nil || id < span.lo || id > span.hi || seen[key] {
				return nil, errorf(adbc.StatusIO, "invalid or duplicate key in bounded Flex reply")
			}
			seen[key] = true
			ids[key] = id
		}
		sort.Slice(keys, func(i, j int) bool { return ids[keys[i]] < ids[keys[j]] })
		fields := r.req.load
		if r.req.loadAll {
			fields = nil
			for _, c := range r.req.meta.Columns {
				fields = append(fields, c.field())
				if c.MissingThrough > 0 {
					fields = append(fields, nullMarker(c.field()))
				}
			}
		}
		rows, err := r.store.fetchRows(ctx, keys, fields)
		if err != nil {
			return nil, err
		}
		for i, row := range rows {
			if row != nil {
				if row[rowIDField] != strconv.FormatInt(ids[keys[i]], 10) {
					return nil, errorf(adbc.StatusIO, "Flex row ID disagrees with its key")
				}
				row["__key"] = keys[i]
			}
		}
		return rows, nil
	}
	return nil, io.EOF
}

// NOCONTENT yields [total,key...] in RESP2 and results[{id:...}] in RESP3.
// Warnings are errors: an incomplete response must never look successful.
func parseBoundedSearch(reply any) (int64, []string, error) {
	count, err := parseSearchCount(reply)
	if err != nil {
		return 0, nil, err
	}
	var keys []string
	if list, ok := reply.([]any); ok {
		for _, v := range list[1:] {
			key, ok := v.(string)
			if !ok {
				return 0, nil, errorf(adbc.StatusIO, "malformed bounded Search key")
			}
			keys = append(keys, key)
		}
	} else if fields, ok := redisReplyMap(reply); ok {
		if w, exists := fields["warning"]; exists {
			warnings, ok := w.([]any)
			if !ok || len(warnings) > 0 {
				return 0, nil, errorf(adbc.StatusIO, "bounded Search returned warnings; query aborted")
			}
		}
		results, ok := fields["results"].([]any)
		if !ok {
			return 0, nil, errorf(adbc.StatusIO, "malformed bounded Search results")
		}
		for _, v := range results {
			fields, ok := redisReplyMap(v)
			if !ok {
				return 0, nil, errorf(adbc.StatusIO, "malformed bounded Search result")
			}
			key, ok := fields["id"].(string)
			if !ok {
				return 0, nil, errorf(adbc.StatusIO, "missing bounded Search key")
			}
			keys = append(keys, key)
		}
	}
	if count < 0 || count < int64(len(keys)) {
		return 0, nil, errorf(adbc.StatusIO, "invalid bounded Search count")
	}
	return count, keys, nil
}

// Both keys share {meta}. Redis checks and advances the sequence atomically;
// a rejected limit allocation must not make the table's reader reject its
// high-water mark. The accepted arithmetic stays within exact Lua integers.
const flexAllocateRowIDs = `
local n = tonumber(ARGV[1])
local maximum = tonumber(ARGV[2])
local current = tonumber(redis.call('GET', KEYS[1]) or '0')
if not current or current < 0 or n < 1 or current > maximum - n then
    return redis.error_reply('ADBC_FLEX_ROW_ID_LIMIT')
end
local metadata = redis.call('GET', KEYS[2]) or ''
local last = redis.call('INCRBY', KEYS[1], ARGV[1])
return {last, metadata}
`

func (s *store) allocateFlexRowIDs(ctx context.Context, meta *tableMeta, n int) (int64, string, error) {
	reply, err := newRedisFunction(flexAllocateRowIDs).Run(ctx, s.redis(ctx), []string{seqKey(meta.Schema, meta.Name), metaKey(meta.Schema, meta.Name)}, n, exactDoubleLimit).Slice()
	if err != nil {
		if strings.Contains(err.Error(), "ADBC_FLEX_ROW_ID_LIMIT") {
			return 0, "", flexUnsupported("row IDs beyond 2^53")
		}
		return 0, "", wrapRedis(err, "failed to allocate row ids")
	}
	if len(reply) != 2 {
		return 0, "", errorf(adbc.StatusInternal, "malformed Flex allocation reply")
	}
	last, ok := redisReplyInt64(reply[0])
	raw, rawOK := reply[1].(string)
	if !ok || !rawOK {
		return 0, "", errorf(adbc.StatusInternal, "malformed Flex allocation values")
	}
	return last, raw, nil
}

// A moving managed table is write-fenced by the existing rekey machinery.
// Enumerate disjoint numeric ranges without unsupported aggregate cursors;
// fetch only identity fields before the caller copies/converts authoritative HASHes.
func (s *store) walkFlexKeys(ctx context.Context, meta *tableMeta, visit func([]string) error) error {
	if err := s.checkRangeReadiness(ctx, meta.index()); err != nil {
		return err
	}
	cursor, err := s.openRangeReader(ctx, &aggRequest{meta: meta, index: meta.index(), query: "*"})
	if err != nil {
		return err
	}
	defer cursor.close(ctx)
	for {
		rows, err := cursor.next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			if row != nil {
				keys = append(keys, row["__key"])
			}
		}
		if err := visit(keys); err != nil {
			return err
		}
	}
}

// Flex copies HASH fields rather than DUMP/RESTORE. Restoring a disk-backed
// HASH into another prefix can leave Search memberships coupled: deleting the
// copy then removes the source from its index even though its HASH still exists.
// Independent HSET objects keep each physical generation's index membership.
func (s *store) copyFlexRows(ctx context.Context, job *rekeyJob, keys []string) error {
	for first := 0; first < len(keys); first += pipelineChunk {
		batch := keys[first:min(first+pipelineChunk, len(keys))]
		pipe := s.redis(ctx).Pipeline()
		rows := make([]*goredis.MapStringStringCmd, len(batch))
		for i, key := range batch {
			rows[i] = pipe.HGetAll(ctx, key)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return wrapRedis(err, "Flex rename: reading HASHes failed")
		}
		pipe = s.redis(ctx).Pipeline()
		for i, key := range batch {
			fields, err := rows[i].Result()
			if err != nil {
				return wrapRedis(err, "Flex rename: reading HASH failed")
			}
			if len(fields) == 0 {
				continue
			}
			pipe.HSet(ctx, job.KeyPrefix+strings.TrimPrefix(key, job.OldPrefix), fields)
		}
		if err := job.mayAct(); err != nil {
			return err
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return wrapRedis(err, "Flex rename: copying HASHes failed")
		}
	}
	return nil
}
