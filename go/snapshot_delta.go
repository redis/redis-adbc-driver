// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const snapshotMaxSegments = 8
const snapshotDeletedField = "__adbc_snapshot_deleted"
const snapshotDeltaPage = 256

type snapshotSegment struct {
	Prefix string `json:"prefix"`
	Index  string `json:"index"`
	Rows   int64  `json:"rows"`
}

func snapshotMembers(id string) string { return snapshotPrefix + "members:" + id }
func (m *tableMeta) snapshotSegments() []snapshotSegment {
	out := append([]snapshotSegment(nil), m.SnapshotSegments...)
	n := int64(0)
	if m.SnapshotRows != nil {
		n = *m.SnapshotRows
	}
	return append(out, snapshotSegment{Prefix: m.prefix(), Index: m.index(), Rows: n})
}

// snapshotKeyPair returns a row's logical key and its key in a source. A
// table's newest segment uses the table's own prefix, so both are one string
// there, saving an allocation per row read (#652).
func snapshotKeyPair(logicalPrefix, physicalPrefix, id string) (logical, physical string) {
	logical = logicalPrefix + id
	if physicalPrefix == logicalPrefix {
		return logical, logical
	}
	return logical, physicalPrefix + id
}

func snapshotDirectoryMember(key string) string {
	id := snapshotDataID(key)
	if id == "" {
		return ""
	}
	suffix, ok := strings.CutPrefix(key, snapshotRowPrefix(key))
	if !ok {
		return ""
	}
	n, err := strconv.ParseInt(suffix, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != suffix {
		return ""
	}
	return fmt.Sprintf("%020d", n)
}

// Each source is an immutable sorted row-ID directory. Equal IDs from every
// segment are advanced together; the newest wins, including tombstones. Only
// winning HASHes are fetched, and predicates run after this merge.
type snapshotDeltaSource struct {
	segment snapshotSegment
	offset  int64
	ids     []string
	at      int
	done    bool
	// from is a pending seek bound (zero-padded ID). The first page counts the
	// members below it and reads the page at it in one round trip.
	from string
	// reached: a page ended at or past the scan's through bound, so every
	// later member is outside the range and no further page is read.
	reached bool
}
type snapshotDeltaScan struct {
	store             *store
	meta              *tableMeta
	sources           []snapshotDeltaSource
	fields            []string
	last              string
	pageRows          int
	directoryPageRows int // bounded ordinary single-generation reads; zero uses the merge default
	through           string
	keepDeleted       bool                // partial compaction must shadow preserved older segments
	pageFilter        *snapshotPageFilter // query-only; never used by compaction or publication
}

func newSnapshotDeltaScan(s *store, m *tableMeta, fields []string) *snapshotDeltaScan {
	d := &snapshotDeltaScan{store: s, meta: m, fields: fields}
	for _, seg := range m.snapshotSegments() {
		d.sources = append(d.sources, snapshotDeltaSource{segment: seg})
	}
	return d
}

// Seek each exact directory to a live partition's lower bound. Directories
// have score zero and lexically ordered decimal IDs, so no floating point
// interval or repeated full-table scan is needed. The seek itself is deferred
// to each source's first page (head), which reads it in the same round trip.
func (d *snapshotDeltaScan) seek(ctx context.Context, lo, hi int64) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	d.through = fmt.Sprintf("%020d", hi)
	from := fmt.Sprintf("%020d", lo)
	for i := range d.sources {
		d.sources[i].from = from
	}
	return nil
}

// seekPage reads a seeking source's first page by value together with the
// count of members below its bound, so later pages continue by rank exactly
// as after a separate ZLEXCOUNT seek.
func (d *snapshotDeltaScan) seekPage(ctx context.Context, src *snapshotDeltaSource, page int) ([]string, error) {
	members := snapshotMembers(snapshotDataID(src.segment.Prefix))
	pipe := d.store.redis(ctx).Pipeline()
	below := pipe.ZLexCount(ctx, members, "-", "("+src.from)
	first := pipe.ZRangeArgs(ctx, goredis.ZRangeArgs{Key: members, Start: "[" + src.from, Stop: "+", ByLex: true, Count: int64(page)})
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, wrapRedis(err, "failed to seek snapshot partition directory")
	}
	n, err := below.Result()
	if err != nil {
		return nil, wrapRedis(err, "failed to seek snapshot partition directory")
	}
	ids, err := first.Result()
	if err != nil {
		return nil, wrapRedis(err, "failed to read snapshot row directory")
	}
	src.offset, src.from = n, ""
	return ids, nil
}
func (d *snapshotDeltaScan) head(ctx context.Context, i int) (string, error) {
	src := &d.sources[i]
	if src.at == len(src.ids) && !src.done && !src.reached {
		// A checkpointed compaction discards this scanner after one batch.
		// Respect its smaller page bound instead of repeatedly fetching and
		// throwing away directory entries beyond that checkpoint.
		page := snapshotDeltaPage
		if d.directoryPageRows > 0 {
			page = d.directoryPageRows
		}
		if d.pageRows > 0 {
			page = min(page, d.pageRows)
		}
		var ids []string
		var err error
		if src.from != "" {
			ids, err = d.seekPage(ctx, src, page)
		} else {
			phase := addressDiscoveryPhases(ctx)
			var start time.Time
			if phase != nil {
				start = time.Now()
			}
			ids, err = d.store.redis(ctx).ZRange(ctx, snapshotMembers(snapshotDataID(src.segment.Prefix)), src.offset, src.offset+int64(page)-1).Result()
			if phase != nil {
				phase.directoryNanos.Add(time.Since(start).Nanoseconds())
				phase.directoryCalls.Add(1)
				phase.directoryRows.Add(int64(len(ids)))
			}
			if err != nil {
				err = wrapRedis(err, "failed to read snapshot row directory")
			}
		}
		if err != nil {
			return "", err
		}
		src.ids, src.at = ids, 0
		src.offset += int64(len(ids))
		src.done = len(ids) < page
		src.reached = d.through != "" && len(ids) > 0 && ids[len(ids)-1] >= d.through
		if src.done && !snapshotOwns(ctx, src.segment.Prefix) && src.offset != src.segment.Rows {
			return "", errorf(adbc.StatusIO, "published snapshot row directory changed")
		}
	}
	if src.at == len(src.ids) {
		return "", nil
	}
	id := src.ids[src.at]
	if len(id) != 20 {
		return "", errorf(adbc.StatusIO, "invalid snapshot row directory entry")
	}
	return id, nil
}
func (d *snapshotDeltaScan) nextKeys(ctx context.Context) ([]string, []string, error) {
	for {
		logical, physical, err := d.nextDirectoryKeys(ctx)
		if err != nil || d.pageFilter == nil {
			return logical, physical, err
		}
		// The merge has already advanced every source, including a filtered
		// winner's older versions. An empty candidate page is not EOF.
		logical, physical, err = d.pageFilter.filter(ctx, logical, physical)
		if err != nil || len(logical) != 0 {
			return logical, physical, err
		}
	}
}

func (d *snapshotDeltaScan) nextDirectoryKeys(ctx context.Context) ([]string, []string, error) {
	var logical, physical []string
	limit := d.pageRows
	if limit == 0 {
		limit = snapshotDeltaPage
	}
	for len(logical) < limit {
		if err := cancelled(ctx); err != nil {
			return nil, nil, err
		}
		smallest := ""
		for i := range d.sources {
			id, err := d.head(ctx, i)
			if err != nil {
				return nil, nil, err
			}
			if id != "" && (smallest == "" || id < smallest) {
				smallest = id
			}
		}
		if smallest == "" || d.through != "" && smallest > d.through {
			break
		}
		winner := -1
		// head has loaded each source's current page. Read those positions
		// directly instead of allocating a scratch head slice for every row.
		for i := range d.sources {
			src := &d.sources[i]
			if src.at < len(src.ids) && src.ids[src.at] == smallest {
				winner = i
				src.at++
			}
		}
		n, err := strconv.ParseInt(smallest, 10, 64)
		if err != nil || n < 1 || smallest[0] != '0' {
			return nil, nil, errorf(adbc.StatusIO, "invalid snapshot row identity")
		}
		d.last = smallest
		// head requires exactly 20 bytes. A positive int64 fits in 19 decimal
		// digits, so leading zero plus successful ParseInt proves canonical
		// zero padding; no formatting allocation is needed to recheck it.
		id := strings.TrimLeft(smallest, "0")
		l, p := snapshotKeyPair(d.meta.prefix(), d.sources[winner].segment.Prefix, id)
		logical, physical = append(logical, l), append(physical, p)
	}
	if len(logical) == 0 {
		return nil, nil, io.EOF
	}
	return logical, physical, nil
}

func (d *snapshotDeltaScan) next(ctx context.Context) ([]string, []aggRow, error) {
	logical, physical, err := d.nextKeys(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows, err := d.store.fetchSnapshotPhysical(ctx, physical, d.fields)
	if err != nil {
		return nil, nil, err
	}
	keys := logical[:0]
	out := rows[:0]
	for i, row := range rows {
		if row == nil {
			return nil, nil, errorf(adbc.StatusIO, "snapshot directory references a missing row")
		}
		if row[rowIDField] != strings.TrimPrefix(logical[i], d.meta.prefix()) {
			return nil, nil, errorf(adbc.StatusIO, "snapshot row identity does not match its directory")
		}
		if row[snapshotDeletedField] == "1" && !d.keepDeleted {
			continue
		}
		keys = append(keys, logical[i])
		out = append(out, row)
	}
	return keys, out, nil
}
func (s *store) fetchSnapshotPhysical(ctx context.Context, keys, fields []string) ([]aggRow, error) {
	if fields == nil {
		if conn := s.arrowHashConnection(ctx, keys); conn != nil {
			return conn.readFullArrowHashes(ctx, keys, false)
		}
		out := make([]aggRow, len(keys))
		p := s.redis(ctx).Pipeline()
		cmds := make([]*goredis.MapStringStringCmd, len(keys))
		for i, key := range keys {
			cmds[i] = p.HGetAll(ctx, key)
		}
		if _, err := p.Exec(ctx); err != nil {
			return nil, wrapRedis(err, "failed to read snapshot row images")
		}
		for i, cmd := range cmds {
			v := cmd.Val()
			if len(v) > 0 {
				out[i] = aggRow(v)
			}
		}
		return out, nil
	}
	fields = append(append([]string(nil), fields...), snapshotDeletedField)
	return s.fetchRows(ctx, keys, fields)
}

// Direct row-ID lookups preserve exact IDs and resolve newest-to-oldest without
// enumerating other rows. Tombstones stop lookup just like a live replacement.
func (s *store) fetchSnapshotVisible(ctx context.Context, m *tableMeta, keys, fields []string) ([]aggRow, error) {
	out, _, err := s.resolveSnapshotVisible(ctx, m, keys, fields, nil)
	return out, err
}

// resolveSnapshotVisible is fetchSnapshotVisible. A non-nil newest holds the
// newest segment's rows for keys, already read with fields in a read scope
// (fetchSnapshotVisibleLeased). sent reports whether any command was sent.
func (s *store) resolveSnapshotVisible(ctx context.Context, m *tableMeta, keys, fields []string, newest []aggRow) (out []aggRow, sent bool, err error) {
	strict, _ := ctx.Value(snapshotDirectReadKey{}).(bool)
	out = make([]aggRow, len(keys))
	resolved := make([]bool, len(keys))
	segments := m.snapshotSegments()
	point := newest == nil && !strict && len(keys) == 1 && snapshotOf(ctx) != nil && snapshotOf(ctx).write
	for seg := len(segments) - 1; seg >= 0; seg-- {
		var physical []string
		var slots []int
		for i, key := range keys {
			if !resolved[i] {
				suffix, ok := strings.CutPrefix(key, m.prefix())
				if !ok {
					return nil, sent, errorf(adbc.StatusIO, "invalid logical snapshot key")
				}
				physical = append(physical, segments[seg].Prefix+suffix)
				slots = append(slots, i)
			}
		}
		if len(slots) == 0 {
			break
		}
		var rows []aggRow
		absenceVerified := false
		if newest != nil && seg == len(segments)-1 {
			if len(newest) != len(physical) {
				return nil, sent, errorf(adbc.StatusIO, "invalid newest snapshot rows")
			}
			rows = newest
		} else {
			if point {
				var row aggRow
				sent = true
				row, absenceVerified, err = s.fetchSnapshotPoint(ctx, segments[seg], physical[0], fields)
				if err != nil {
					return nil, sent, err
				}
				if absenceVerified {
					rows = []aggRow{row}
				} else {
					point = false
				}
			}
			if !absenceVerified {
				sent = true
				rows, err = s.fetchSnapshotPhysical(ctx, physical, fields)
				if err != nil {
					return nil, sent, err
				}
			}
		}
		var members []bool
		if strict {
			sent = true
			members, err = s.snapshotDirectMembers(ctx, segments[seg], physical)
			if err != nil {
				return nil, sent, err
			}
		}
		for j, row := range rows {
			if strict {
				if row == nil && members[j] {
					return nil, sent, errorf(adbc.StatusIO, "snapshot directory references a missing row")
				}
				if row != nil && !members[j] {
					return nil, sent, errorf(adbc.StatusIO, "direct snapshot HASH is not a registered row")
				}
				if row == nil {
					continue
				}
			} else if row == nil && !absenceVerified {
				sent = true
				if err := s.verifySnapshotMissingRow(ctx, segments[seg], physical[j]); err != nil {
					return nil, sent, err
				}
			}
			if row != nil {
				if row[rowIDField] != strings.TrimPrefix(physical[j], segments[seg].Prefix) {
					return nil, sent, errorf(adbc.StatusIO, "snapshot row identity does not match its key")
				}
				i := slots[j]
				resolved[i] = true
				if row[snapshotDeletedField] != "1" {
					out[i] = row
				}
			}
		}
	}
	return out, sent, nil
}

// directReadLeasePipelined reports whether a page of direct row-ID keys can
// send its statement lease checks in the newest segment's row-read pipeline
// (fetchSnapshotVisibleLeased) instead of around it. Only a managed read scope
// with its own pin and the per-row HMGET reader qualifies; shared views keep
// their terminal-loss handling, and writers, strict partition reads, live
// tables and the batched reader keep their standalone checks.
func (s *store) directReadLeasePipelined(ctx context.Context, m *tableMeta, keys, fields []string) bool {
	scope := snapshotOf(ctx)
	if !s.snapshots || scope == nil || scope.store != s || scope.pin == nil || scope.pin.shared != nil || scope.pin.store != s || scope.write || scope.maintenance {
		return false
	}
	if m.Live || snapshotDataID(m.prefix()) == "" || len(fields) == 0 || len(keys) == 0 || len(keys) > pipelineChunk {
		return false
	}
	if strict, _ := ctx.Value(snapshotDirectReadKey{}).(bool); strict {
		return false
	}
	return !s.hashBatchEligible(ctx, keys, snapshotReplyFields(fields))
}

// fetchSnapshotVisibleLeased is fetchSnapshotVisible for a page that
// directReadLeasePipelined admits. It sends the pin's unchanged lease check,
// the newest segment's HMGETs and a second lease check in one non-retried
// pipeline, in that order, so Redis still validates the lease before and after
// the read. Nothing is cached or resent. proven reports that the second check
// came after every read; otherwise (a missing-row proof or an older segment
// was read) the caller checks the lease again after this returns.
func (s *store) fetchSnapshotVisibleLeased(ctx context.Context, m *tableMeta, keys, fields []string) (rows []aggRow, proven bool, err error) {
	pin := snapshotOf(ctx).pin
	segments := m.snapshotSegments()
	newest := segments[len(segments)-1].Prefix
	physical := make([]string, len(keys))
	for i, key := range keys {
		suffix, ok := strings.CutPrefix(key, m.prefix())
		if !ok {
			return nil, false, errorf(adbc.StatusIO, "invalid logical snapshot key")
		}
		physical[i] = newest + suffix
	}
	if err := pin.validLocal(ctx); err != nil {
		return nil, false, err
	}
	replyFields := snapshotReplyFields(fields)
	pipe := s.redis(ctx).Pipeline()
	before := pin.queueValid(ctx, pipe)
	cmds := queueHashFetchCommands(ctx, pipe, physical, replyFields)
	after := pin.queueValid(ctx, pipe)
	_, execErr := pipe.Exec(ctx)
	// Resolve in the order the standalone checks would have failed. Exec
	// reports the first error by position, so it never decides which command
	// failed; it only rejects a batch whose own replies look complete.
	if err := before.command.Err(); err != nil {
		return nil, false, wrapRedis(transportContextError(ctx, err), "failed to validate statement snapshot")
	}
	if err := pin.validLocal(ctx); err != nil {
		return nil, false, err
	}
	if err := pin.validReply(ctx, before.command); err != nil {
		return nil, false, err
	}
	values, err := hashCommandValues(cmds)
	if err != nil {
		return nil, false, err
	}
	if err := after.command.Err(); err != nil {
		return nil, false, wrapRedis(transportContextError(ctx, err), "failed to validate statement snapshot")
	}
	if execErr != nil {
		return nil, false, wrapRedis(transportContextError(ctx, execErr), "failed to read rows")
	}
	if err := pin.validReply(ctx, after.command); err != nil {
		return nil, false, err
	}
	newestRows := make([]aggRow, len(values))
	for i, vals := range values {
		newestRows[i] = hashValueRow(replyFields, vals)
	}
	rows, sent, err := s.resolveSnapshotVisible(ctx, m, keys, fields, newestRows)
	return rows, err == nil && !sent, err
}

func (e *executor) writeSnapshotUpdates(ctx context.Context, m *tableMeta, changes []rowChange) error {
	keys := make([]string, len(changes))
	for i, ch := range changes {
		keys[i] = ch.key
	}
	for start := 0; start < len(keys); start += pipelineChunk {
		end := min(start+pipelineChunk, len(keys))
		rows, err := e.store.fetchSnapshotVisible(ctx, m, keys[start:end], nil)
		if err != nil {
			return err
		}
		images := make([]snapshotInsertRow, 0, len(rows))
		for i, row := range rows {
			if row == nil {
				return errorf(adbc.StatusIO, "snapshot UPDATE target disappeared")
			}
			ch := changes[start+i]
			for _, f := range ch.del {
				delete(row, f)
			}
			for j := 0; j < len(ch.set); j += 2 {
				row[fmt.Sprint(ch.set[j])] = fmt.Sprint(ch.set[j+1])
			}
			delete(row, snapshotDeletedField)
			fields := []any{rowIDField, row[rowIDField]}
			for field, value := range row {
				if field != rowIDField {
					fields = append(fields, field, value)
				}
			}
			images = append(images, snapshotInsertRow{key: ch.key, member: snapshotDirectoryMember(ch.key), fields: fields})
		}
		if err := e.store.writeSnapshotImages(ctx, m.prefix(), images, true); err != nil {
			return wrapRedis(err, "failed to stage snapshot replacements")
		}
		if testHookRowsWritten != nil {
			testHookRowsWritten(m, end)
		}
	}
	return e.store.checkWritten(ctx, m)
}
func (e *executor) writeSnapshotDeletes(ctx context.Context, m *tableMeta, keys []string) error {
	for start := 0; start < len(keys); start += pipelineChunk {
		images := make([]snapshotInsertRow, 0, min(pipelineChunk, len(keys)-start))
		for _, key := range keys[start:min(start+pipelineChunk, len(keys))] {
			id, ok := strings.CutPrefix(key, m.prefix())
			if !ok {
				return errorf(adbc.StatusIO, "invalid snapshot DELETE target")
			}
			images = append(images, snapshotInsertRow{key: key, member: snapshotDirectoryMember(key), fields: []any{rowIDField, id, snapshotDeletedField, "1"}})
		}
		if err := e.store.writeSnapshotImages(ctx, m.prefix(), images, true); err != nil {
			return wrapRedis(err, "failed to stage snapshot tombstones")
		}
		if testHookRowsWritten != nil {
			testHookRowsWritten(m, min(start+pipelineChunk, len(keys)))
		}
	}
	return e.store.checkWritten(ctx, m)
}

// Ordinary writes allocate one empty delta. Compaction runs separately; the
// hard segment bound applies backpressure without copying table rows here.
func (s *store) prepareSnapshotDelta(ctx context.Context, schema, table string) error {
	old, err := s.getTable(ctx, schema, table)
	if err != nil {
		return err
	}
	if old.Unmanaged {
		return unmanagedUnsupported("managed row staging")
	}
	if snapshotOwns(ctx, old.prefix()) {
		return nil
	}
	if len(old.snapshotSegments()) >= snapshotMaxSegments {
		s.wakeSnapshotCompactor()
		return stateErrorf("40001", "snapshot segment limit reached; background compaction is pending; retry the statement")
	}
	nm, err := s.claimNames(ctx, schema, table, old.SnapshotAccessID)
	if err != nil {
		return err
	}
	next := *old
	next.KeyPrefix, next.IndexName, next.PrefixGen = nm.prefix, nm.index, 0
	next.SnapshotRows = nil
	segments := old.snapshotSegments()
	// Empty initial tables need no history or overlay decoding.
	if len(old.SnapshotSegments) == 0 && old.SnapshotRows != nil && *old.SnapshotRows == 0 && !old.SnapshotOverlay {
		next.SnapshotSegments = nil
		next.SnapshotOverlay = false
	} else {
		next.SnapshotSegments = segments
		next.SnapshotOverlay = true
	}

	deferSnapshotIndex(ctx, &next)
	raw, err := json.Marshal(&next)
	if err != nil {
		return err
	}
	p := s.redis(ctx).Pipeline()
	p.Set(ctx, metaKey(schema, table), raw, 0)
	if _, err := p.Exec(ctx); err != nil {
		// Includes the private metadata copy that resolving the key runs. A
		// stopped caller is CANCELLED/TIMEOUT; the private workspace is aborted.
		return wrapRedis(err, "failed to stage the snapshot table descriptor")
	}
	return nil
}
