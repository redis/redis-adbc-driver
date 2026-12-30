// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// flexRowIndexAudit is one managed row index as Search reports it.
type flexRowIndexAudit struct {
	index, prefix string
	rows          int64    // exact directory cardinality
	docs          int64    // FT.INFO num_docs
	failures      int64    // FT.INFO hash_indexing_failures
	results       []string // FT.SEARCH * keys, duplicates included
	rowIDCount    int64    // the publication proof's @__rowid:[1 +inf] count
	missed        []string // directory keys that a singleton INKEYS count misses
}

func (a flexRowIndexAudit) String() string {
	distinct := slices.Clone(a.results)
	sort.Strings(distinct)
	distinct = slices.Compact(distinct)
	return fmt.Sprintf("%s: rows=%d num_docs=%d failures=%d search=%d distinct=%d rowid=%d inkeys_missed=%v",
		a.index, a.rows, a.docs, a.failures, len(a.results), len(distinct), a.rowIDCount, a.missed)
}

// auditFlexRowIndexes reads every managed row index with raw commands.
func auditFlexRowIndexes(t *testing.T, ctx context.Context, raw goredis.UniversalClient) []flexRowIndexAudit {
	t.Helper()
	indexes, err := raw.Do(ctx, "FT._LIST").StringSlice()
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(indexes)
	var out []flexRowIndexAudit
	for _, index := range indexes {
		reply, err := raw.Do(ctx, "FT.INFO", index).Result()
		if err != nil {
			t.Fatal(err)
		}
		info := indexInfoOf(reply)
		if len(info.prefixes) != 1 || snapshotDataID(info.prefixes[0]) == "" || snapshotRowPrefix(info.prefixes[0]) != info.prefixes[0] {
			continue
		}
		a := flexRowIndexAudit{index: index, prefix: info.prefixes[0], docs: info.numDocs, failures: info.failures}
		members, err := raw.ZRange(ctx, snapshotMembers(snapshotDataID(a.prefix)), 0, -1).Result()
		if err != nil {
			t.Fatal(err)
		}
		a.rows = int64(len(members))
		reply, err = raw.Do(ctx, "FT.SEARCH", index, "*", "NOCONTENT", "LIMIT", 0, 10000, "DIALECT", 2).Result()
		if err != nil {
			t.Fatal(err)
		}
		if a.results, err = parseSearchKeys(reply); err != nil {
			t.Fatal(err)
		}
		reply, err = raw.Do(ctx, "FT.SEARCH", index, "@"+rowIDField+":[1 +inf]", "LIMIT", 0, 0, "DIALECT", 2).Result()
		if err != nil {
			t.Fatal(err)
		}
		if a.rowIDCount, err = parseSearchCount(reply); err != nil {
			t.Fatal(err)
		}
		for _, member := range members {
			key := a.prefix + strings.TrimLeft(member, "0")
			reply, err := raw.Do(ctx, "FT.SEARCH", index, "*", "INKEYS", 1, key, "LIMIT", 0, 0, "DIALECT", 2).Result()
			if err != nil {
				t.Fatal(err)
			}
			if n, err := parseSearchCount(reply); err != nil {
				t.Fatal(err)
			} else if n == 0 {
				a.missed = append(a.missed, strings.TrimPrefix(key, a.prefix))
			}
		}
		out = append(out, a)
	}
	return out
}

// largeBlobRecord is (id, blob) rows with one blob of each size.
func largeBlobRecord(sizes ...int) arrow.RecordBatch {
	ids := array.NewInt64Builder(memory.DefaultAllocator)
	blobs := array.NewStringBuilder(memory.DefaultAllocator)
	defer ids.Release()
	defer blobs.Release()
	for i, size := range sizes {
		ids.Append(int64(i + 1))
		blobs.Append(strings.Repeat("z", size))
	}
	idArray, blobArray := ids.NewArray(), blobs.NewArray()
	defer idArray.Release()
	defer blobArray.Release()
	schema := arrow.NewSchema([]arrow.Field{{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true}, {Name: "blob", Type: arrow.BinaryTypes.String, Nullable: true}}, nil)
	return array.NewRecordBatch(schema, []arrow.Array{idArray, blobArray}, int64(len(sizes)))
}

// Search on Flex FT.SEARCH INKEYS misses a HASH that the write taking it over
// 8 MiB indexed, and a later write to it leaves a duplicate document (#796).
// Managed rows of 8-24 MiB are allowed on Flex. Each managed row image is one
// HSET; publication and read proofs count index documents. Probe every
// managed write path that indexes such a row (deferred row-ID notification,
// early Arrow append index, compaction's empty final index) and the Flex read
// paths. Run on Flex (REDIS_SNAPSHOT_FLEX=true) and RAM.
func TestFlexManagedLargeHashes(t *testing.T) {
	flex := os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	maintenance := stmt.(*statementImpl).conn.store
	h.afterExec = func() { snapshotDrainCompactionTest(t, maintenance) }
	const mib = 1 << 20
	// Publication and read proofs compare document counts with directories,
	// so every managed row index must hold one document per row: a ghost or
	// duplicate fails them, and a missing row offset by an extra document
	// would pass them wrongly.
	audit := func(what string) {
		t.Helper()
		for _, a := range auditFlexRowIndexes(t, h.ctx, raw) {
			t.Logf("%s: %v", what, a)
			if a.docs != a.rows || a.rowIDCount != a.rows || int64(len(a.results)) != a.rows || a.failures != 0 {
				t.Fatalf("%s: index documents do not match its directory: %v", what, a)
			}
		}
	}
	s := snapshotTestStore(t, raw)
	// Flex reads of a never-overlaid single-segment table take Search's
	// complete candidates, without INKEYS, for a pushed filter. Check that
	// reader for query, pushed or not.
	candidates := func(table, query string, want ...string) {
		t.Helper()
		read, meta := flexSnapshotTableTest(t, s, h.ctx, table)
		c, err := openFlexSnapshotCandidates(read, s, meta, query, nil, nil)
		if err != nil {
			t.Fatal("complete candidates:", err)
		}
		if c == nil {
			if flex {
				t.Fatalf("no complete Flex candidates for %q on %d segments", query, len(meta.snapshotSegments()))
			}
			return
		}
		var got []string
		for {
			logical, _, err := c.nextKeys(read)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range logical {
				got = append(got, strings.TrimPrefix(key, meta.prefix()))
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("complete candidates for %q: %v, want %v", query, got, want)
		}
		// The INKEYS page filter is wired only in tests. Record what it keeps.
		if f := newSnapshotPageFilter(read, s, meta, query); f != nil && len(meta.snapshotSegments()) == 1 {
			members, err := raw.ZRange(h.ctx, snapshotMembers(snapshotDataID(meta.snapshotSegments()[0].Prefix)), 0, -1).Result()
			if err != nil {
				t.Fatal(err)
			}
			var logical, physical []string
			for _, member := range members {
				id := strings.TrimLeft(member, "0")
				logical = append(logical, meta.prefix()+id)
				physical = append(physical, meta.snapshotSegments()[0].Prefix+id)
			}
			kept, _, err := f.filter(read, logical, physical)
			for i := range kept {
				kept[i] = strings.TrimPrefix(kept[i], meta.prefix())
			}
			t.Logf("test-only INKEYS page filter for %q kept %v of %v (err %v)", query, kept, want, err)
		}
	}

	// Deferred path: rows are written without an index; the final index is
	// created with SKIPINITIALSCAN and populated by unchanged row-ID HSETs.
	h.exec("CREATE TABLE s (id BIGINT, n BIGINT, blob VARCHAR NOINDEX)")
	h.exec(fmt.Sprintf("INSERT INTO s VALUES (1, 1, 'a'), (2, 2, repeat('x', %d)), (3, 3, repeat('x', %d))", 7*mib, 9*mib))
	audit("deferred INSERT")
	h.expectRows("SELECT COUNT(*) FROM s", "3")
	h.expectRows("SELECT id, length(blob) FROM s ORDER BY id", "1|1", fmt.Sprintf("2|%d", 7*mib), fmt.Sprintf("3|%d", 9*mib))
	h.expectRows("SELECT id FROM s WHERE n >= 2 ORDER BY id", "2", "3")
	query, _ := h.pushedWhere(raw, "SELECT id FROM s WHERE n >= 2")
	if flex && query != "@n:[2 +inf]" {
		t.Fatalf("pushed %q", query)
	}
	candidates("s", query, "2", "3")

	// Early append index: every public column NOINDEX, so the empty final
	// index exists before the first row image.
	h.exec("CREATE TABLE a (id BIGINT NOINDEX, blob VARCHAR NOINDEX)")
	rec := largeBlobRecord(1, 7*mib, 9*mib)
	defer rec.Release()
	observer := &snapshotAppendIndexObserver{}
	ctx, _ := statisticsHookedTransport(t, h, observer)
	if err := followupIngest(ctx, h.conn, "a", adbc.OptionValueIngestModeAppend, rec); err != nil {
		t.Fatal(err)
	}
	if observer.creates.Load() != 1 || observer.rows.Load() != 3 || observer.notifications.Load() != 0 {
		t.Fatalf("append did not use its early index: creates=%d rows=%d notifications=%d", observer.creates.Load(), observer.rows.Load(), observer.notifications.Load())
	}
	audit("early append")
	h.expectRows("SELECT COUNT(*) FROM a", "3")
	h.expectRows("SELECT id, length(blob) FROM a ORDER BY id", "1|1", fmt.Sprintf("2|%d", 7*mib), fmt.Sprintf("3|%d", 9*mib))

	// Compaction: four segments start background compaction, whose output
	// index is created empty before the first complete-image copy.
	h.exec(fmt.Sprintf("INSERT INTO s VALUES (4, 4, repeat('y', %d))", 9*mib))
	h.exec("UPDATE s SET n = 30 WHERE id = 3")
	h.exec("DELETE FROM s WHERE id = 1")
	snapshotReapTest(s, h.ctx)
	audit("after compaction")
	h.expectRows("SELECT COUNT(*) FROM s", "3")
	h.expectRows("SELECT id, n, length(blob) FROM s ORDER BY id", fmt.Sprintf("2|2|%d", 7*mib), fmt.Sprintf("3|30|%d", 9*mib), fmt.Sprintf("4|4|%d", 9*mib))
	h.expectRows("SELECT id FROM s WHERE n >= 4 ORDER BY id", "3", "4")
	if _, meta := flexSnapshotTableTest(t, s, h.ctx, "s"); !strings.HasSuffix(meta.snapshotSegments()[0].Index, "compacted") || len(meta.snapshotSegments()) != 1 {
		t.Fatalf("s was not compacted to one segment: %+v", meta.snapshotSegments())
	}
	// After DML, Flex pushes no filter to Search, even once compacted.
	if query, _ := h.pushedWhere(raw, "SELECT id FROM s WHERE n >= 4"); flex && query != "*" {
		t.Fatalf("pushed %q for an overlaid Flex table", query)
	}
	candidates("s", "@n:[4 +inf]", "3", "4")

	// An INSERT-only table compacted from four segments: its filters aren't
	// pushed either, but its compacted index holds two INKEYS-missed matches
	// for the complete-candidate reader.
	h.exec("CREATE TABLE c (id BIGINT, n BIGINT, blob VARCHAR NOINDEX)")
	h.exec("INSERT INTO c VALUES (1, 1, 'a')")
	h.exec(fmt.Sprintf("INSERT INTO c VALUES (2, 2, repeat('x', %d))", 9*mib))
	h.exec("INSERT INTO c VALUES (3, 3, 'b')")
	h.exec(fmt.Sprintf("INSERT INTO c VALUES (4, 4, repeat('y', %d))", 9*mib))
	snapshotReapTest(s, h.ctx)
	audit("INSERT-only compaction")
	if _, meta := flexSnapshotTableTest(t, s, h.ctx, "c"); !strings.HasSuffix(meta.snapshotSegments()[0].Index, "compacted") || len(meta.snapshotSegments()) != 1 {
		t.Fatalf("c was not compacted to one segment: %+v", meta.snapshotSegments())
	}
	h.expectRows("SELECT id, length(blob) FROM c WHERE n >= 2 ORDER BY id", fmt.Sprintf("2|%d", 9*mib), "3|1", fmt.Sprintf("4|%d", 9*mib))
	candidates("c", "@n:[2 +inf]", "2", "3", "4")

	// Raw controls: a second write to a missed HASH, and a DEL of one.
	for _, index := range []string{"probe_idx", "probe_late_idx"} {
		_ = raw.Do(h.ctx, "FT.DROPINDEX", index).Err()
	}
	if err := raw.Do(h.ctx, "FT.CREATE", "probe_idx", "ON", "HASH", "PREFIX", 1, "probe:", "SCHEMA", rowIDField, "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if err := maintenance.client.HSet(h.ctx, fmt.Sprintf("probe:%d", i), rowIDField, i, "blob", strings.Repeat("p", 9*mib)).Err(); err != nil {
			t.Fatal(err)
		}
	}
	probe := func(index, what string, keys ...string) {
		t.Helper()
		info, err := raw.Do(h.ctx, "FT.INFO", index).Result()
		if err != nil {
			t.Fatal(err)
		}
		reply, err := raw.Do(h.ctx, "FT.SEARCH", index, "*", "NOCONTENT", "LIMIT", 0, 100, "DIALECT", 2).Result()
		if err != nil {
			t.Fatal(err)
		}
		results, _ := parseSearchKeys(reply)
		var missed []string
		for _, key := range keys {
			reply, err := raw.Do(h.ctx, "FT.SEARCH", index, "*", "INKEYS", 1, key, "LIMIT", 0, 0, "DIALECT", 2).Result()
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := parseSearchCount(reply); n == 0 {
				missed = append(missed, key)
			}
		}
		sort.Strings(results)
		t.Logf("%s: num_docs=%d search=%v inkeys_missed=%v", what, indexInfoOf(info).numDocs, results, missed)
	}
	probe("probe_idx", "raw: three 9 MiB HSETs", "probe:1", "probe:2", "probe:3")
	if err := raw.HSet(h.ctx, "probe:2", rowIDField, 2).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Del(h.ctx, "probe:3").Err(); err != nil {
		t.Fatal(err)
	}
	probe("probe_idx", "raw: probe:2 rewritten, probe:3 deleted", "probe:1", "probe:2", "probe:3")
	// A HASH written before its index exists, then notified as the driver does.
	if err := maintenance.client.HSet(h.ctx, "late:1", rowIDField, 1, "blob", strings.Repeat("l", 9*mib)).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Do(h.ctx, "FT.CREATE", "probe_late_idx", "ON", "HASH", "PREFIX", 1, "late:", "SKIPINITIALSCAN", "SCHEMA", rowIDField, "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, "late:1", rowIDField, 1).Err(); err != nil {
		t.Fatal(err)
	}
	probe("probe_late_idx", "raw: one notification of a 9 MiB HASH", "late:1")
	if err := raw.HSet(h.ctx, "late:1", rowIDField, 1).Err(); err != nil {
		t.Fatal(err)
	}
	probe("probe_late_idx", "raw: a second notification", "late:1")
	for _, index := range []string{"probe_idx", "probe_late_idx"} {
		_ = raw.Do(h.ctx, "FT.DROPINDEX", index).Err()
	}
	raw.Del(h.ctx, "probe:1", "probe:2", "probe:3", "late:1")
}

// An interrupted compaction copy keeps a durable incomplete marker. Flex must
// retire its output, since a second write to a HASH over 8 MiB can duplicate
// the Search document. Both Flex and RAM must finish and read back exactly.
func TestFlexCompactionIncompleteCopyLargeRow(t *testing.T) {
	const blob = 9 << 20
	flex := os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(id INTEGER, v INTEGER, blob VARCHAR NOINDEX)")
	h.exec(fmt.Sprintf("INSERT INTO t VALUES (1, 1, repeat('x', %d)), (2, 1, 'small')", blob))
	for i := 0; i < 3; i++ {
		h.exec("UPDATE t SET v = v + 1")
	}
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	// The fault must reach the server with the full 9 MiB copy packet.
	s := stmt.(*statementImpl).conn.store
	token := snapshotID()
	if started, err := s.startSnapshotCompaction(h.ctx, token); err != nil || !started {
		t.Fatal("compaction admission", started, err)
	}
	job, err := s.readSnapshotCompaction(h.ctx)
	if err != nil || job == nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.releaseSnapshotCompaction(h.ctx, token) })
	hook := newCompactionPartialCopyHook(t, raw)
	addTestHook(s.client, hook)
	if _, err := s.snapshotCompactionStep(h.ctx, token); err == nil || !hook.fired.Load() || !strings.Contains(err.Error(), "injected incomplete compaction copy") {
		t.Fatalf("copy did not reach the injected failure: %v", err)
	}
	durable, err := s.readSnapshotCompaction(h.ctx)
	if err != nil || durable == nil || durable.CopyPending == nil {
		t.Fatal("no incomplete copy marker", err)
	}
	if n, err := raw.HStrLen(h.ctx, job.Prefix+"1", "blob").Result(); err != nil || n != blob {
		t.Fatalf("the interrupted batch did not copy the large row first: %d %v", n, err)
	}
	if err := s.releaseSnapshotCompaction(h.ctx, token); err != nil {
		t.Fatal(err)
	}
	snapshotReapTest(s, h.ctx)
	snapshotDrainCompactionTest(t, s)
	h.expectRows("SELECT id, v, length(blob) FROM t ORDER BY id", fmt.Sprintf("1|4|%d", blob), "2|4|5")
	_, meta := flexSnapshotTableTest(t, s, h.ctx, "t")
	segments := meta.snapshotSegments()
	if len(segments) != 1 {
		t.Fatalf("compaction left %d segments", len(segments))
	}
	// Flex retires the interrupted output and copies into a fresh prefix and
	// index; RAM resumes in place.
	retire := snapshotCompactionRetiresIncomplete(s, job)
	if retire != flex {
		t.Fatalf("retire %v in Flex %v", retire, flex)
	}
	if fresh := segments[0].Prefix != job.Prefix; fresh != retire {
		t.Fatalf("compacted into %s, interrupted output %s (retire %v)", segments[0].Prefix, job.Prefix, retire)
	}
	snapshotReapTest(s, h.ctx)
	if retire && raw.Exists(h.ctx, job.Prefix+"1").Val() != 0 {
		t.Fatal("retired compaction output was not reclaimed")
	}
	for _, a := range auditFlexRowIndexes(t, h.ctx, raw) {
		t.Logf("after compaction: %v", a)
		if a.docs != a.rows || a.rowIDCount != a.rows || int64(len(a.results)) != a.rows || a.failures != 0 {
			t.Fatalf("index documents do not match its directory: %v", a)
		}
	}
}

// A worker retires an incomplete copy in Flex mode, and for a table Flex mode
// created even when its own connection uses default mode.
func TestSnapshotCompactionRetiresIncomplete(t *testing.T) {
	for _, c := range []struct{ flex, plain, want bool }{{false, false, false}, {true, false, true}, {false, true, true}, {true, true, true}} {
		j := &snapshotCompactionJob{Source: &tableMeta{PlainIndex: c.plain}}
		if got := snapshotCompactionRetiresIncomplete(&store{flex: c.flex}, j); got != c.want {
			t.Errorf("flex=%v plain=%v: retire %v, want %v", c.flex, c.plain, got, c.want)
		}
	}
}
