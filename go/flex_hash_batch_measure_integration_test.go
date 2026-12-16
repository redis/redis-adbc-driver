// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// An opt-in measurement, not a regression test
// (docs/sdlc/changes/flex-hash-batch-measure): does the FCALL_RO HASH batch
// reader (hash_batch_read.go), which hashBatchEligible refuses in Flex mode,
// speed managed scans on Software Flex v2 with Search on disk? It runs only
// with FBM_ACTION set, against a disposable Flex database named by REDIS_URI,
// and writes one JSON result to FBM_OUT. The record's fbm_measure.py drives it
// and samples the shard's counters around each run.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// fbmColumns is ClickBench's hits schema (105 columns, lower-cased as the
// upstream PostgreSQL DDL creates them): b BIGINT, i INTEGER, s SMALLINT,
// t TEXT, T TIMESTAMP, d DATE.
var fbmColumns = strings.Fields(`watchid:b javaenable:s title:t goodevent:s eventtime:T eventdate:d
counterid:i clientip:i regionid:i userid:b counterclass:s os:s useragent:s url:t referer:t
isrefresh:s referercategoryid:s refererregionid:i urlcategoryid:s urlregionid:i
resolutionwidth:s resolutionheight:s resolutiondepth:s flashmajor:s flashminor:s flashminor2:t
netmajor:s netminor:s useragentmajor:s useragentminor:t cookieenable:s javascriptenable:s
ismobile:s mobilephone:s mobilephonemodel:t params:t ipnetworkid:i traficsourceid:s
searchengineid:s searchphrase:t advengineid:s isartifical:s windowclientwidth:s
windowclientheight:s clienttimezone:s clienteventtime:T silverlightversion1:s
silverlightversion2:s silverlightversion3:i silverlightversion4:s pagecharset:t codeversion:i
islink:s isdownload:s isnotbounce:s funiqid:b originalurl:t hid:i isoldcounter:s isevent:s
isparameter:s dontcounthits:s withhash:s hitcolor:t localeventtime:T age:s sex:s income:s
interests:s robotness:s remoteip:i windowname:i openername:i historylength:s
browserlanguage:t browsercountry:t socialnetwork:t socialaction:t httperror:s sendtiming:i
dnstiming:i connecttiming:i responsestarttiming:i responseendtiming:i fetchtiming:i
socialsourcenetworkid:s socialsourcepage:t paramprice:b paramorderid:t paramcurrency:t
paramcurrencyid:s openstatservicename:t openstatcampaignid:t openstatadid:t
openstatsourceid:t utmsource:t utmmedium:t utmcampaign:t utmcontent:t utmterm:t fromtag:t
hasgclid:s refererhash:b urlhash:b clid:i`)

func fbmSchema() *arrow.Schema {
	fields := make([]arrow.Field, len(fbmColumns))
	for i, c := range fbmColumns {
		name, kind, _ := strings.Cut(c, ":")
		var typ arrow.DataType
		switch kind {
		case "b":
			typ = arrow.PrimitiveTypes.Int64
		case "i":
			typ = arrow.PrimitiveTypes.Int32
		case "s":
			typ = arrow.PrimitiveTypes.Int16
		case "t":
			typ = arrow.BinaryTypes.String
		case "T":
			typ = arrow.FixedWidthTypes.Timestamp_us
		case "d":
			typ = arrow.FixedWidthTypes.Date32
		}
		fields[i] = arrow.Field{Name: name, Type: typ, Nullable: false}
	}
	return arrow.NewSchema(fields, nil)
}

func fbmMix(row int64, col int) uint64 {
	x := uint64(row)*0x9E3779B97F4A7C15 + uint64(col+1)*0xBF58476D1CE4E5B9
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	return x ^ x>>31
}

// fbmText is a deterministic ClickBench-like value: URLs over 64 bytes (so
// the HASH is not a listpack, as with real hits rows), titles, sparse
// referers and search phrases, short codes and many empty strings.
func fbmText(name string, row int64, h uint64) string {
	switch name {
	case "url":
		return fmt.Sprintf("https://www.example.com/catalog/section-%04d/item.html?id=%d&utm=%016x", h%10000, row, h)
	case "title":
		return fmt.Sprintf("Example page %06d about item %016x - shop", h%1000000, h)
	case "referer":
		if h%10 < 6 {
			return fmt.Sprintf("https://search.example.org/results?q=%016x&page=%d", h, h%50)
		}
	case "searchphrase":
		if h%100 < 15 {
			return fmt.Sprintf("phrase %x words", h%0xffffff)
		}
	case "originalurl":
		if h%10 == 0 {
			return fmt.Sprintf("https://m.example.com/%x", h)
		}
	case "pagecharset":
		return []string{"utf-8", "windows-1251"}[h%2]
	case "browserlanguage":
		return []string{"ru", "en", "de"}[h%3]
	case "browsercountry":
		return []string{"RU", "US", "DE", "UA"}[h%4]
	case "mobilephonemodel":
		if h%10 == 0 {
			return "iPhone 12"
		}
	case "useragentminor":
		return []string{"0", "D3", "12"}[h%3]
	case "hitcolor":
		return []string{"5", "F", "D"}[h%3]
	case "flashminor2":
		if h%4 == 0 {
			return "0"
		}
	}
	return ""
}

// fbmReader yields rows 1..n in 4,096-row batches, generated on demand.
type fbmReader struct {
	refs   atomic.Int64
	schema *arrow.Schema
	n, at  int64
	cur    arrow.RecordBatch
}

func (r *fbmReader) Retain()               { r.refs.Add(1) }
func (r *fbmReader) Schema() *arrow.Schema { return r.schema }
func (r *fbmReader) Err() error            { return nil }
func (r *fbmReader) Record() arrow.RecordBatch {
	return r.cur
}
func (r *fbmReader) RecordBatch() arrow.RecordBatch { return r.cur }
func (r *fbmReader) Release() {
	if r.refs.Add(-1) == 0 && r.cur != nil {
		r.cur.Release()
		r.cur = nil
	}
}

func (r *fbmReader) Next() bool {
	if r.cur != nil {
		r.cur.Release()
		r.cur = nil
	}
	if r.at >= r.n {
		return false
	}
	end := min(r.at+4096, r.n)
	b := array.NewRecordBuilder(memory.DefaultAllocator, r.schema)
	defer b.Release()
	const base = int64(1372636800) // 2013-07-01T00:00:00Z
	for row := r.at + 1; row <= end; row++ {
		for c, f := range r.schema.Fields() {
			h := fbmMix(row, c)
			switch fb := b.Field(c).(type) {
			case *array.Int64Builder:
				switch f.Name {
				case "watchid":
					fb.Append(row)
				default:
					fb.Append(int64(h >> 1))
				}
			case *array.Int32Builder:
				switch {
				case f.Name == "counterid":
					fb.Append(int32(h % 100000))
				case h%10 < 5:
					fb.Append(0)
				default:
					fb.Append(int32(h % (1 << 31)))
				}
			case *array.Int16Builder:
				switch {
				case f.Name == "resolutionwidth":
					fb.Append(int16(1000 + h%1000))
				case f.Name == "advengineid":
					fb.Append(int16(map[bool]uint64{true: h % 30, false: 0}[h%6 == 0]))
				case h%10 < 6:
					fb.Append(0)
				default:
					fb.Append(int16(h % 32768))
				}
			case *array.StringBuilder:
				fb.Append(fbmText(f.Name, row, h))
			case *array.TimestampBuilder:
				fb.Append(arrow.Timestamp((base + row) * 1_000_000))
			case *array.Date32Builder:
				fb.Append(arrow.Date32((base + row) / 86400))
			}
		}
	}
	r.cur = b.NewRecordBatch()
	r.at = end
	return true
}

type fbmResult struct {
	Action      string         `json:"action"`
	Table       string         `json:"table"`
	Mode        string         `json:"mode,omitempty"`
	Workers     string         `json:"workers,omitempty"`
	Query       string         `json:"query,omitempty"`
	SQL         string         `json:"sql,omitempty"`
	Seconds     float64        `json:"seconds"`
	Rows        int64          `json:"rows"`
	Digest      string         `json:"digest,omitempty"`
	Diagnostics map[string]any `json:"diagnostics,omitempty"`
	Probe       map[string]any `json:"probe,omitempty"`
	Extra       map[string]any `json:"extra,omitempty"`
}

func fbmWrite(t *testing.T, r fbmResult) {
	t.Helper()
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) == nil {
		if r.Extra == nil {
			r.Extra = map[string]any{}
		}
		r.Extra["client_cpu_s"] = time.Duration(ru.Utime.Nano() + ru.Stime.Nano()).Seconds()
	}
	b, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if out := os.Getenv("FBM_OUT"); out != "" {
		if err := os.WriteFile(out, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(string(b))
}

func fbmOpen(t *testing.T, extra map[string]string) (adbc.DatabaseWithContext, adbc.ConnectionWithContext) {
	t.Helper()
	opts := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI"), OptionStringFlex: "true", OptionStringStatementTimeout: "6h"}
	for k, v := range extra {
		opts[k] = v
	}
	ctx := context.Background()
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(opts))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx); _ = db.Close(ctx) })
	return db, conn
}

// fbmProbe times a GET of one small, always hot key on its own connection
// every 5 ms: a request queued behind a blocked shard main thread waits.
type fbmProbe struct {
	stop chan struct{}
	done sync.WaitGroup
	lat  []time.Duration
	errs int
}

func startFBMProbe(t *testing.T) *fbmProbe {
	t.Helper()
	opts, err := goredis.ParseURL(os.Getenv("REDIS_URI"))
	if err != nil {
		t.Fatal(err)
	}
	opts.Protocol, opts.PoolSize, opts.MinIdleConns = 3, 1, 1
	c := goredis.NewClient(opts)
	ctx := context.Background()
	if err := c.Set(ctx, "fbm:probe", "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	p := &fbmProbe{stop: make(chan struct{})}
	p.done.Add(1)
	go func() {
		defer p.done.Done()
		defer c.Close()
		for {
			select {
			case <-p.stop:
				return
			default:
			}
			start := time.Now()
			if err := c.Get(ctx, "fbm:probe").Err(); err != nil {
				p.errs++
			}
			p.lat = append(p.lat, time.Since(start))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return p
}

func (p *fbmProbe) finish() map[string]any {
	close(p.stop)
	p.done.Wait()
	lat := slices.Clone(p.lat)
	slices.Sort(lat)
	if len(lat) == 0 {
		return map[string]any{"count": 0}
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	q := func(f float64) float64 { return ms(lat[min(len(lat)-1, int(f*float64(len(lat))))]) }
	over := func(d time.Duration) int {
		n := 0
		for _, l := range lat {
			if l > d {
				n++
			}
		}
		return n
	}
	return map[string]any{"count": len(lat), "errors": p.errs, "p50_ms": q(0.5), "p99_ms": q(0.99), "p999_ms": q(0.999),
		"max_ms": ms(lat[len(lat)-1]), "over_10ms": over(10 * time.Millisecond), "over_50ms": over(50 * time.Millisecond), "over_250ms": over(250 * time.Millisecond)}
}

func TestFlexHashBatchMeasure(t *testing.T) {
	action := os.Getenv("FBM_ACTION")
	if action == "" || os.Getenv("REDIS_URI") == "" {
		t.Skip("opt-in measurement: set FBM_ACTION and REDIS_URI to a disposable Software Flex database")
	}
	t.Cleanup(func() { hashBatchFlexMeasurement.Store(false) })
	table := os.Getenv("FBM_TABLE")
	switch action {
	case "load":
		fbmLoad(t, table)
	case "scan":
		fbmScan(t, table)
	case "primitive":
		fbmPrimitive(t, table)
	case "limits":
		fbmLimits(t)
	default:
		t.Fatalf("unknown FBM_ACTION %q", action)
	}
}

func fbmLoad(t *testing.T, table string) {
	n, err := strconv.ParseInt(os.Getenv("FBM_ROWS"), 10, 64)
	if err != nil || n < 1 {
		t.Fatal("FBM_ROWS", err)
	}
	ctx := context.Background()
	_, conn := fbmOpen(t, nil)
	h := &sqlHarness{t: t, ctx: ctx, conn: conn}
	h.exec("DROP TABLE IF EXISTS " + table)
	st, err := conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(ctx)
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: table, adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeCreate,
		// One indexed column: the scans below read rows, and a 105-column
		// disk index (the pilot's) is a separate cost at load.
		OptionStringIngestIndexColumns: "watchid"} {
		if err := st.SetOption(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	reader := &fbmReader{schema: fbmSchema(), n: n}
	reader.refs.Store(1)
	start := time.Now()
	if err := st.BindStream(ctx, reader); err != nil {
		t.Fatal(err)
	}
	reader.Release()
	got, err := st.ExecuteUpdate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seconds := time.Since(start).Seconds()
	rows, _ := h.query("SELECT COUNT(*), MIN(watchid), MAX(watchid) FROM " + table)
	if got != n || len(rows) != 1 || rows[0] != fmt.Sprintf("%d|1|%d", n, n) {
		t.Fatalf("loaded %d, count %v, want %d", got, rows, n)
	}
	raw := h.rawClient()
	m := h.inspectTable(raw, defaultSchema, table)
	segs := m.snapshotSegments()
	extra := map[string]any{"segments": len(segs)}
	if len(segs) > 0 {
		extra["prefix_bytes"] = len(segs[0].Prefix)
		if usage, err := raw.MemoryUsage(ctx, segs[0].Prefix+"1").Result(); err == nil {
			extra["memory_usage_row_1"] = usage
		}
	}
	fbmWrite(t, fbmResult{Action: "load", Table: table, Seconds: seconds, Rows: got, Extra: extra})
}

var fbmQueries = map[string]string{
	// ClickBench Q3's shape: three projected columns over every row.
	"narrow": "SELECT SUM(advengineid), COUNT(*), AVG(resolutionwidth) FROM %s",
	// Every column of every row.
	"wide": "SELECT * FROM %s",
}

func fbmScan(t *testing.T, table string) {
	mode, workers, query := os.Getenv("FBM_MODE"), os.Getenv("FBM_WORKERS"), os.Getenv("FBM_QUERY")
	batch := mode == "batch"
	if !batch && mode != "legacy" {
		t.Fatalf("FBM_MODE %q", mode)
	}
	sql, ok := fbmQueries[query]
	if !ok {
		t.Fatalf("FBM_QUERY %q", query)
	}
	sql = fmt.Sprintf(sql, table)
	hashBatchFlexMeasurement.Store(batch)
	_, conn := fbmOpen(t, map[string]string{OptionStringHashBatchReads: strconv.FormatBool(batch), OptionStringQueryWorkers: workers, OptionStringQueryWorkerBudget: workers})
	ctx := context.Background()
	st, err := conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(ctx)
	diagPath := filepath.Join(t.TempDir(), "scan.json")
	if err := st.(adbc.GetSetOptionsWithContext).SetOption(ctx, OptionStringExecutionDiagnosticsFile, diagPath); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSqlQuery(ctx, sql); err != nil {
		t.Fatal(err)
	}
	repeat := 1
	if v, err := strconv.Atoi(os.Getenv("FBM_REPEAT")); err == nil && v > 1 {
		repeat = v
	}
	probe := startFBMProbe(t)
	var rows int64
	var digest string
	var each []float64
	keep := map[string]any{}
	start := time.Now()
	for iter := 0; iter < repeat; iter++ {
		began := time.Now()
		r, _, err := st.ExecuteQuery(ctx)
		if err != nil {
			probe.finish()
			t.Fatal(err)
		}
		var n, sumWatch, urlBytes int64
		var first []string
		for r.Next() {
			rec := r.RecordBatch()
			n += rec.NumRows()
			for c, f := range rec.Schema().Fields() {
				col := rec.Column(c)
				switch {
				case query == "narrow" && rec.NumRows() > 0:
					first = append(first, col.ValueStr(0))
				case f.Name == "watchid":
					for _, v := range col.(*array.Int64).Int64Values() {
						sumWatch += v
					}
				case f.Name == "url":
					s := col.(*array.String)
					for i := 0; i < s.Len(); i++ {
						urlBytes += int64(len(s.Value(i)))
					}
				}
			}
		}
		if err := r.Err(); err != nil {
			probe.finish()
			t.Fatal(err)
		}
		r.Release()
		each = append(each, time.Since(began).Seconds())
		d := strings.Join(first, "|")
		if query == "wide" {
			d = fmt.Sprintf("%d|%d|%d", n, sumWatch, urlBytes)
		}
		if iter > 0 && d != digest {
			t.Fatalf("iteration %d digest %s, want %s", iter, d, digest)
		}
		digest, rows = d, n
		b, err := os.ReadFile(diagPath)
		if err != nil {
			t.Fatal(err)
		}
		var diag map[string]any
		if err := json.Unmarshal(b, &diag); err != nil {
			t.Fatal(err)
		}
		// Counters add up over iterations; the rest is the last one's.
		for k, v := range diag {
			if !(strings.HasPrefix(k, "redis_") || strings.Contains(k, "rows") || k == "plan" || k == "worker_grant" || k == "phase") {
				continue
			}
			if f, ok := v.(float64); ok && k != "worker_grant" {
				prev, _ := keep[k].(float64)
				keep[k] = prev + f
			} else {
				keep[k] = v
			}
		}
	}
	seconds := time.Since(start).Seconds()
	probed := probe.finish()
	// Snapshot pins add an FCALL_RO or so per worker either way: compare
	// HMGETs with the rows processed.
	processed, _ := keep["processed_rows"].(float64)
	hmget, _ := keep["redis_hmget_commands"].(float64)
	if batch && hmget > processed/8 {
		t.Errorf("batch mode did not batch: %v", keep)
	}
	if !batch && hmget < processed*9/10 {
		t.Errorf("legacy mode batched: %v", keep)
	}
	fbmWrite(t, fbmResult{Action: "scan", Table: table, Mode: mode, Workers: workers, Query: query, SQL: sql, Seconds: seconds, Rows: rows, Digest: digest, Diagnostics: keep, Probe: probed,
		Extra: map[string]any{"repeat": repeat, "iteration_seconds": each}})
}

// fbmPrimitive issues one read pattern over FBM_COUNT consecutive physical
// rows from row ID FBM_START, one call at a time on one connection, so each
// call's own latency and the probe's show whether a call blocks the shard.
func fbmPrimitive(t *testing.T, table string) {
	ctx := context.Background()
	_, conn := fbmOpen(t, nil) // loads the driver's Redis Functions
	h := &sqlHarness{t: t, ctx: ctx, conn: conn}
	raw := h.rawClient()
	m := h.inspectTable(raw, defaultSchema, table)
	segs := m.snapshotSegments()
	if len(segs) != 1 {
		t.Fatalf("%d segments", len(segs))
	}
	prefix := segs[0].Prefix
	startID, _ := strconv.ParseInt(os.Getenv("FBM_START"), 10, 64)
	count, _ := strconv.ParseInt(os.Getenv("FBM_COUNT"), 10, 64)
	pattern := os.Getenv("FBM_PATTERN")
	var fields []string
	var per int
	var batch bool
	switch pattern {
	case "hmget-narrow-1000", "hmget-narrow-128", "fcall-narrow-128":
		fields = []string{rowIDField, "advengineid", "resolutionwidth", snapshotDeletedField}
	case "hmget-wide-1000", "hmget-wide-38", "fcall-wide-38", "fcall-wide-128":
		fields = []string{rowIDField}
		for _, c := range fbmColumns {
			name, _, _ := strings.Cut(c, ":")
			fields = append(fields, name)
		}
		fields = append(fields, snapshotDeletedField)
	default:
		t.Fatalf("FBM_PATTERN %q", pattern)
	}
	batch = strings.HasPrefix(pattern, "fcall")
	per, _ = strconv.Atoi(pattern[strings.LastIndex(pattern, "-")+1:])
	keys := make([]string, 0, count)
	for id := startID; id < startID+count; id++ {
		keys = append(keys, prefix+strconv.FormatInt(id, 10))
	}
	probe := startFBMProbe(t)
	var calls []time.Duration
	var read, missing int64
	var valueBytes int64
	start := time.Now()
	for at := 0; at < len(keys); {
		var got int
		callStart := time.Now()
		if batch {
			end := min(at+per, len(keys))
			args := hashBatchRead.Args(end - at)
			for _, k := range keys[at:end] {
				args = append(args, k)
			}
			for _, f := range fields {
				args = append(args, f)
			}
			cmd := goredis.NewCmd(ctx, args...)
			if err := raw.Process(ctx, cmd); err != nil {
				probe.finish()
				t.Fatalf("call at %d: %v", at, err)
			}
			v, err := cmd.Slice()
			if err != nil || len(v) != 2 {
				probe.finish()
				t.Fatalf("reply %v %v", v, err)
			}
			n := v[0].(int64)
			for _, row := range v[1].([]any) {
				for _, val := range row.([]any) {
					if s, ok := val.(string); ok {
						valueBytes += int64(len(s))
					}
				}
				if row.([]any)[0] == nil {
					missing++
				}
			}
			if n == 0 {
				probe.finish()
				t.Fatalf("zero-row batch at %d", at)
			}
			got = int(n)
		} else {
			end := min(at+per, len(keys))
			pipe := raw.Pipeline()
			cmds := make([]*goredis.SliceCmd, 0, end-at)
			for _, k := range keys[at:end] {
				cmds = append(cmds, pipe.HMGet(ctx, k, fields...))
			}
			if _, err := pipe.Exec(ctx); err != nil {
				probe.finish()
				t.Fatal(err)
			}
			for _, c := range cmds {
				vals := c.Val()
				for _, val := range vals {
					if s, ok := val.(string); ok {
						valueBytes += int64(len(s))
					}
				}
				if vals[0] == nil {
					missing++
				}
			}
			got = end - at
		}
		calls = append(calls, time.Since(callStart))
		read += int64(got)
		at += got
	}
	seconds := time.Since(start).Seconds()
	probed := probe.finish()
	slices.Sort(calls)
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	extra := map[string]any{"pattern": pattern, "fields": len(fields), "per_call": per, "calls": len(calls), "missing": missing, "value_bytes": valueBytes,
		"call_p50_ms": ms(calls[len(calls)/2]), "call_p99_ms": ms(calls[min(len(calls)-1, len(calls)*99/100)]), "call_max_ms": ms(calls[len(calls)-1]),
		"start": startID, "count": count}
	if missing != 0 {
		t.Errorf("%d rows missing", missing)
	}
	fbmWrite(t, fbmResult{Action: "primitive", Table: table, Seconds: seconds, Rows: read, Probe: probed, Extra: extra})
}

// fbmLimits calls the batch function directly on synthetic canonical row
// keys (schema fbmlimits): 128 rows of 107 fields, past the client's own
// row bound, then rows of FBM_BIG_MB each, which the server reads into the
// Lua heap before its reply budget stops it. FBM_LIMITS_PHASE=write writes
// the keys; read (the default after write) only reads them, so a scan in
// between can move them to flash.
func fbmLimits(t *testing.T) {
	ctx := context.Background()
	_, conn := fbmOpen(t, nil)
	h := &sqlHarness{t: t, ctx: ctx, conn: conn}
	raw := h.rawClient()
	const hex = "0123456789abcdef0123456789abcdef"
	prefix := hex + "~fbmlimits:{meta}:snapshot:17:rows:" + hex + ":"
	bigMB, _ := strconv.Atoi(os.Getenv("FBM_BIG_MB"))
	if bigMB == 0 {
		bigMB = 20
	}
	fields := []string{rowIDField}
	for _, c := range fbmColumns {
		name, _, _ := strings.Cut(c, ":")
		fields = append(fields, name)
	}
	fields = append(fields, snapshotDeletedField)
	phase := os.Getenv("FBM_LIMITS_PHASE")
	small := func(i int) string { return prefix + strconv.Itoa(i) }
	big := func(i int) string { return prefix + "big" + strconv.Itoa(i) }
	if phase == "write" || phase == "" {
		for i := 1; i <= 128; i++ {
			vals := []any{rowIDField, strconv.Itoa(i), snapshotDeletedField, "0"}
			for _, f := range fields[1 : len(fields)-1] {
				vals = append(vals, f, fmt.Sprintf("%040x", fbmMix(int64(i), len(f))))
			}
			if err := raw.HSet(ctx, small(i), vals...).Err(); err != nil {
				t.Fatal(err)
			}
		}
		blob := strings.Repeat("x", bigMB<<20)
		for i := 1; i <= 4; i++ {
			if err := raw.HSet(ctx, big(i), rowIDField, "big"+strconv.Itoa(i), "title", blob, snapshotDeletedField, "0").Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if phase == "write" {
		fbmWrite(t, fbmResult{Action: "limits", Table: "fbmlimits", Extra: map[string]any{"phase": "write", "big_mb": bigMB}})
		return
	}
	luaMemory := func() string {
		info, err := raw.Info(ctx, "memory").Result()
		if err != nil {
			return "error: " + err.Error()
		}
		for _, line := range strings.Split(info, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "used_memory_lua:"); ok {
				return v
			}
		}
		return "absent"
	}
	call := func(keys []string) map[string]any {
		args := hashBatchRead.Args(len(keys))
		for _, k := range keys {
			args = append(args, k)
		}
		for _, f := range fields {
			args = append(args, f)
		}
		cmd := goredis.NewCmd(ctx, args...)
		start := time.Now()
		err := raw.Process(ctx, cmd)
		out := map[string]any{"keys": len(keys), "ms": float64(time.Since(start).Microseconds()) / 1000, "lua_memory_after": luaMemory()}
		if err != nil {
			out["error"] = err.Error()
			return out
		}
		v, err := cmd.Slice()
		if err != nil || len(v) != 2 {
			out["error"] = fmt.Sprint("reply ", err)
			return out
		}
		out["returned"] = v[0]
		return out
	}
	var smallKeys []string
	for i := 1; i <= 128; i++ {
		smallKeys = append(smallKeys, small(i))
	}
	results := map[string]any{"lua_memory_before": luaMemory(), "big_mb": bigMB, "phase": phase}
	results["small_128x107"] = call(smallKeys)
	results["small_38x107"] = call(smallKeys[:38])
	var repeated []any
	for i := 0; i < 6; i++ {
		// A confirmed prefix of the first two rows, the third oversized.
		repeated = append(repeated, call([]string{small(1), small(2), big(1 + i%4), big(1 + (i+1)%4), small(3), small(4), small(5), small(6)}))
		// An oversized first row: a zero-row reply.
		repeated = append(repeated, call([]string{big(1 + i%4), big(1 + (i+1)%4), small(3), small(4), small(5), small(6), small(7), small(8)}))
	}
	results["oversized"] = repeated
	if phase == "cleanup" {
		for i := 1; i <= 128; i++ {
			_ = raw.Del(ctx, small(i)).Err()
		}
		for i := 1; i <= 4; i++ {
			_ = raw.Del(ctx, big(i)).Err()
		}
	}
	fbmWrite(t, fbmResult{Action: "limits", Table: "fbmlimits", Extra: results})
}
