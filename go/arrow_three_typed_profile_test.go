// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// Run only on an exclusively owned, externally verified Software fixture.
// The same test file is compiled against both parent and candidate revisions.
func TestArrowThreeTypedProfile(t *testing.T) {
	out := os.Getenv("REDIS_ARROW_THREE_TYPED_PROFILE")
	if out == "" {
		t.Skip("set REDIS_ARROW_THREE_TYPED_PROFILE on a verified owned fixture")
	}
	columns, err := strconv.Atoi(os.Getenv("REDIS_SOURCE_INSERT_COLUMNS"))
	if err != nil || (columns != 3 && columns != 105) {
		t.Fatal("columns must be 3 or 105")
	}
	tagged := os.Getenv("REDIS_SOURCE_INSERT_TAGGED") == "true"
	const count = 10000
	options := map[string]string{OptionStringLiveTables: "true", OptionStringBackend: "arrow", OptionStringFlex: "false"}
	options[OptionStringArrowProfile] = "fastest"
	if value := os.Getenv("REDIS_SOURCE_INSERT_BATCH_ROWS"); value != "" {
		options[OptionStringArrowInsertBatchRows] = value
	}
	h := newSQLHarnessWithOptions(t, options)
	prefix := "profile:source:"
	if tagged {
		prefix += "{source_profile}:"
	}
	f := &hashFixture{h: h, raw: h.rawClient(), opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI")}), prefix: prefix}
	f.clear()
	f.dropStaleLive()
	// The external controller clears this exclusively owned database between runs.
	ints := 2
	if columns == 105 {
		ints = 49
	}
	types := map[string]string{}
	fields := []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}}
	names := make([]string, columns)
	var seed []any
	expected := func(row, col int) string {
		if col < ints {
			return strconv.FormatInt(9007199254740993+int64(row*columns+col), 10)
		}
		return fmt.Sprintf("value_%02d_row_%08d", col, row)
	}
	for c := range columns {
		name := fmt.Sprintf("c%03d", c)
		names[c] = name
		typ := arrow.DataType(arrow.BinaryTypes.String)
		sqlType := "VARCHAR"
		if c < ints {
			typ = arrow.PrimitiveTypes.Int64
			sqlType = "BIGINT"
		}
		fields = append(fields, arrow.Field{Name: name, Type: typ})
		types[name] = sqlType
		seed = append(seed, name, expected(0, c))
	}
	f.hset(prefix+"seed", seed...)
	registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: prefix, Table: "source_insert_profile", Apply: true, Types: types})
	t.Cleanup(func() {
		if err := UnregisterLiveHashes(h.ctx, f.opts, "source_insert_profile"); err != nil {
			t.Error(err)
		}
	})
	makeRecord := func(first, rows int) arrow.RecordBatch {
		b := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
		defer b.Release()
		for row := first; row < first+rows; row++ {
			b.Field(0).(*array.StringBuilder).Append(fmt.Sprintf("%s%08d", prefix, row))
			for c := range columns {
				if c < ints {
					b.Field(c + 1).(*array.Int64Builder).Append(9007199254740993 + int64(row*columns+c))
				} else {
					b.Field(c + 1).(*array.StringBuilder).Append(expected(row, c))
				}
			}
		}
		return b.NewRecordBatch()
	}
	warm := makeRecord(-1, 1)
	defer warm.Release()
	ws := liveArrowStatement(t, f, "source_insert_profile", adbc.OptionValueIngestModeAppend)
	if err := ws.Bind(h.ctx, warm); err != nil {
		t.Fatal(err)
	}
	if n, err := ws.ExecuteUpdate(h.ctx); err != nil || n != 1 {
		t.Fatalf("warmup n=%d err=%v", n, err)
	}
	rec := makeRecord(0, count)
	defer rec.Release()
	st := liveArrowStatement(t, f, "source_insert_profile", adbc.OptionValueIngestModeAppend)
	if err := st.Bind(h.ctx, rec); err != nil {
		t.Fatal(err)
	}
	observer := &arrowThreeCommandObserver{counts: map[string]int{}}
	execCtx := liveArrowExecution(t, f, st, observer)
	before := f.raw.Info(h.ctx, "commandstats").Val()
	var probe *insertLatencyProbe
	if os.Getenv("REDIS_SOURCE_INSERT_PROBE") == "1" {
		probe = startInsertLatencyProbe(t, f)
	}
	start := time.Now()
	n, err := st.ExecuteUpdate(execCtx)
	elapsed := time.Since(start)
	end := time.Now()
	var probeNS []int64
	if probe != nil {
		probeNS = probe.finish(t, start, end)
	}
	after := f.raw.Info(h.ctx, "commandstats").Val()
	if err != nil || n != count {
		t.Fatalf("insert n=%d err=%v", n, err)
	}
	// Validate every requested field of every row independently of the driver.
	for row := 0; row < count; row++ {
		values, err := f.raw.HMGet(h.ctx, fmt.Sprintf("%s%08d", prefix, row), names...).Result()
		if err != nil {
			t.Fatal(err)
		}
		for c, value := range values {
			if value != expected(row, c) {
				t.Fatalf("row %d column %d: got %v", row, c, value)
			}
		}
	}
	value := map[string]any{"rows": count, "columns": columns, "tagged": tagged, "backend": "arrow", "indexes": "all public fields, created before timing", "seconds": elapsed.Seconds(), "validated": true, "commands": observer.counts, "commandstats_before": before, "commandstats_after": after, "scope": "ADBC ExecuteUpdate on bound Arrow batch, includes conversion and acknowledgment; excludes input construction, binding, setup and independent validation"}
	value["insert_batch_rows"] = os.Getenv("REDIS_SOURCE_INSERT_BATCH_ROWS")
	value["probe_ns"] = probeNS
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

// Observe names only on the cancellation-owned execution transport. No payloads,
// keys, credentials or setup commands enter benchmark evidence.
type arrowThreeCommandObserver struct {
	mu     sync.Mutex
	counts map[string]int
}

func (*arrowThreeCommandObserver) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (o *arrowThreeCommandObserver) observe(cmd goredis.Cmder) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.counts[strings.ToLower(cmd.Name())]++
}
func (o *arrowThreeCommandObserver) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error { o.observe(cmd); return next(ctx, cmd) }
}
func (o *arrowThreeCommandObserver) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		for _, cmd := range cmds {
			o.observe(cmd)
		}
		return next(ctx, cmds)
	}
}
