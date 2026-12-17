// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

func TestArrowInsertBatchConfig(t *testing.T) {
	if os.Getenv("REDIS_ARROW_BATCH_TEST") != "1" {
		t.Skip("requires exclusive Software 4x QPF fixture")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	admin, err := newSoftwareACLs(t, h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, err := raw.Do(h.ctx, arrowInsertLimitsCommand, "{batch}:probe").Text()
	var limits map[string]int64
	decodeErr := json.Unmarshal([]byte(data), &limits)
	if err != nil || decodeErr != nil || limits["version"] != 1 {
		t.Fatalf("limits %v %v", limits, err)
	}
	set := func(value int) {
		t.Helper()
		replies, err := admin.shards("CONFIG", "SET", "arrow.hash-insert-max-rows", strconv.Itoa(value))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range replies {
			if r != "OK" {
				t.Fatalf("configuration rejected: %s", r)
			}
		}
	}
	t.Cleanup(func() { set(int(limits["hash-insert-max-rows"])) })
	set(256)
	for _, value := range []string{"0", "127", "16385"} {
		replies, err := admin.shards("CONFIG", "SET", "arrow.hash-insert-max-rows", value)
		if err == nil {
			for _, r := range replies {
				if r == "OK" {
					t.Fatalf("accepted invalid config %s", value)
				}
			}
		}
	}
	const rows = 512
	payload := []byte{1, 0, 1, 0, 1, 'n'}
	keys := make([]any, rows)
	for i := range rows {
		v := strconv.FormatInt(9007199254740993+int64(i), 10)
		payload = binary.BigEndian.AppendUint32(payload, uint32(len(v)))
		payload = append(payload, v...)
		keys[i] = fmt.Sprintf("{batch}:row:%d", i)
	}
	args := append([]any{packedHashInsert, payload}, keys...)
	if err := raw.Do(h.ctx, args...).Err(); err == nil || !strings.Contains(err.Error(), "row limit exceeded") {
		t.Fatalf("row ceiling not enforced: %v", err)
	}
	if raw.Exists(h.ctx, "{batch}:row:0", "{batch}:row:511").Val() != 0 {
		t.Fatal("oversized request mutated rows")
	}
	set(1024)
	r, err := raw.Do(h.ctx, args...).Slice()
	if err != nil || r[0] != int64(rows) {
		t.Fatalf("large packed insert: %v %v", r, err)
	}
	for i := range rows {
		key := fmt.Sprintf("{batch}:row:%d", i)
		if raw.HGet(h.ctx, key, "n").Val() != strconv.FormatInt(9007199254740993+int64(i), 10) {
			t.Fatal("large integer changed")
		}
	}
	// A complete large typed request must retain the guarded stop/partial outcome.
	b := liveArrowRecord(t, []arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, func() [][]any {
		v := make([][]any, rows)
		for i := range v {
			v[i] = []any{int64(9007199254740993 + i)}
		}
		return v
	}()...)
	p, ok := encodeTypedSource([]typedSourceColumn{{meta: columnMeta{Name: "n"}, values: b.Column(0), kind: 1}}, 0, rows, 1<<20)
	if !ok {
		t.Fatal("encode")
	}
	if err := raw.HSet(h.ctx, "{batch}:registry", "t", "current").Err(); err != nil {
		t.Fatal(err)
	}
	typedKeys := make([]any, rows)
	for i := range rows {
		typedKeys[i] = fmt.Sprintf("{batch}:typed:%d", i)
	}
	raw.HSet(h.ctx, typedKeys[300].(string), "n", "preserve")
	a := append([]any{arrowTypedInsertIfCommand, "stop", "t", "current", p, "{batch}:registry"}, typedKeys...)
	r, err = raw.Do(h.ctx, a...).Slice()
	if err != nil || r[0] != int64(300) || r[1] != "collision" || r[2] != int64(300) {
		t.Fatalf("large partial outcome: %v %v", r, err)
	}
	if raw.Exists(h.ctx, typedKeys[299].(string)).Val() != 1 || raw.Exists(h.ctx, typedKeys[301].(string)).Val() != 0 || raw.HGet(h.ctx, typedKeys[300].(string), "n").Val() != "preserve" {
		t.Fatal("partial boundary violated")
	}
	// Malformed/byte-heavy requests still reject before all mutation.
	if raw.Do(h.ctx, arrowTypedInsertCommand, make([]byte, int(limits["bulk-request-max-bytes"])+1), "{batch}:oversize").Err() == nil || raw.Exists(h.ctx, "{batch}:oversize").Val() != 0 {
		t.Fatal("byte guard failed")
	}
	// Exercise a configured 8192-row ceiling on Software, beyond the live appender's
	// separate 4096-row validation window. The 8193rd key must reject pre-write.
	set(8192)
	large := make([][]any, 8192)
	largeKeys := make([]any, len(large))
	for i := range large {
		large[i] = []any{int64(9007199254740993 + i)}
		largeKeys[i] = fmt.Sprintf("{batch}:maximum:%d", i)
	}
	largeRecord := liveArrowRecord(t, []arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, large...)
	largePayload, fits := encodeTypedSource([]typedSourceColumn{{meta: columnMeta{Name: "n"}, values: largeRecord.Column(0), kind: 1}}, 0, len(large), 1<<20)
	if !fits {
		t.Fatal("maximum encode failed")
	}
	largeArgs := append([]any{arrowTypedInsertCommand, largePayload}, largeKeys...)
	r, err = raw.Do(h.ctx, largeArgs...).Slice()
	if err != nil || r[0] != int64(8192) {
		t.Fatalf("maximum request: %v %v", r, err)
	}
	for i, key := range largeKeys {
		if raw.HGet(h.ctx, key.(string), "n").Val() != strconv.FormatInt(9007199254740993+int64(i), 10) {
			t.Fatal("maximum request changed an exact integer")
		}
	}
	tooMany := []any{arrowTypedInsertCommand, largePayload}
	for i := 0; i < 8193; i++ {
		tooMany = append(tooMany, fmt.Sprintf("{batch}:excess:%d", i))
	}
	if err := raw.Do(h.ctx, tooMany...).Err(); err == nil || !strings.Contains(err.Error(), "row limit exceeded") {
		t.Fatalf("8193 rows accepted: %v", err)
	}
	if raw.Exists(h.ctx, "{batch}:excess:0", "{batch}:excess:8192").Val() != 0 {
		t.Fatal("over-limit command wrote a row")
	}
}

func TestArrowInsertBatchDriverClampAndReduction(t *testing.T) {
	if os.Getenv("REDIS_ARROW_BATCH_TEST") != "1" {
		t.Skip("requires exclusive Software 4x QPF fixture")
	}
	for _, mode := range []string{"clamp", "reduce"} {
		t.Run(mode, func(t *testing.T) {
			h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringLiveTables: "true", OptionStringArrowInsertBatchRows: "1024"})
			admin, err := newSoftwareACLs(t, h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			data, err := raw.Do(h.ctx, arrowInsertLimitsCommand, "{source_profile}:probe").Text()
			var old map[string]int64
			decodeErr := json.Unmarshal([]byte(data), &old)
			if err != nil || decodeErr != nil {
				t.Fatal(err)
			}
			set := func(n int) {
				t.Helper()
				r, err := admin.shards("CONFIG", "SET", "arrow.hash-insert-max-rows", strconv.Itoa(n))
				if err != nil {
					t.Fatal(err)
				}
				for _, v := range r {
					if v != "OK" {
						t.Fatal(v)
					}
				}
			}
			t.Cleanup(func() { set(int(old["hash-insert-max-rows"])) })
			set(512)
			const prefix = "batch-driver:{source_profile}:"
			f := &hashFixture{h: h, raw: raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI")}), prefix: prefix}
			f.hset(prefix+"seed", "n", "0", "payload", "seed")
			registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: prefix, Table: "batch_driver", Apply: true, Types: map[string]string{"n": "BIGINT"}})
			values := make([][]any, 1536)
			for i := range values {
				values[i] = []any{fmt.Sprintf("%srow%d", prefix, i), int64(9007199254740993 + i), "a\x00z"}
			}
			st := liveArrowStatement(t, f, "batch_driver", adbc.OptionValueIngestModeAppend)
			bindLiveArrow(t, f, st, liveArrowRecord(t, []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "n", Type: arrow.PrimitiveTypes.Int64}, {Name: "payload", Type: arrow.BinaryTypes.String}}, values...))
			hook := &arrowThreeOutcomeHook{}
			if mode == "reduce" {
				hook.before = func(n int) {
					if n == 2 {
						set(128)
					}
				}
			}
			n, err := st.ExecuteUpdate(liveArrowExecution(t, f, st, hook))
			want := int64(1536)
			calls := 3
			if mode == "reduce" {
				want = 512
				calls = 2
			}
			if n != want || hook.calls != calls || (err != nil) != (mode == "reduce") {
				t.Fatalf("n=%d calls=%d err=%v", n, hook.calls, err)
			}
			for i := range values {
				key := values[i][0].(string)
				if i < int(want) {
					if raw.HGet(h.ctx, key, "n").Val() != strconv.FormatInt(9007199254740993+int64(i), 10) {
						t.Fatal("typed value changed")
					}
				} else if raw.Exists(h.ctx, key).Val() != 0 {
					t.Fatal("unacknowledged tail replayed")
				}
			}
		})
	}
}
