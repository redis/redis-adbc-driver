package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	redis "github.com/redis/go-redis/v9"
)

type profileCounters map[string]uint64

func counterDelta(a, b profileCounters) profileCounters {
	out := profileCounters{}
	for k, v := range b {
		if v >= a[k] {
			out[k] = v - a[k]
		}
	}
	return out
}
func profileServerCounters(root, pidsFile string) (profileCounters, error) {
	out := profileCounters{}
	if pidsFile == "" {
		return out, nil
	}
	b, e := os.ReadFile(pidsFile)
	if e != nil {
		return nil, e
	}
	var ids []int
	if json.Unmarshal(b, &ids) != nil {
		for _, s := range strings.Fields(string(b)) {
			n, e := strconv.Atoi(s)
			if e != nil {
				return nil, e
			}
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("empty server PID list")
	}
	for _, pid := range ids {
		p := filepath.Join(root, strconv.Itoa(pid))
		b, e = os.ReadFile(filepath.Join(p, "stat"))
		if e != nil {
			return nil, e
		}
		s := string(b)
		i := strings.LastIndex(s, ") ")
		if i < 0 {
			return nil, errors.New("invalid proc stat")
		}
		f := strings.Fields(s[i+2:])
		if len(f) < 13 {
			return nil, errors.New("short proc stat")
		}
		for name, pos := range map[string]int{"user_ticks": 11, "system_ticks": 12} {
			v, e := strconv.ParseUint(f[pos], 10, 64)
			if e != nil {
				return nil, e
			}
			out[name] += v
		}
		b, e = os.ReadFile(filepath.Join(p, "io"))
		if e != nil {
			return nil, e
		}
		for _, l := range strings.Split(string(b), "\n") {
			kv := strings.Fields(l)
			if len(kv) != 2 {
				continue
			}
			k := strings.TrimSuffix(kv[0], ":")
			switch k {
			case "rchar", "wchar", "read_bytes", "write_bytes", "syscr", "syscw":
				v, e := strconv.ParseUint(kv[1], 10, 64)
				if e != nil {
					return nil, e
				}
				out[k] += v
			}
		}
	}
	return out, nil
}
func profileCPUSeconds() float64 {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) != nil {
		return 0
	}
	return float64(r.Utime.Sec+r.Stime.Sec) + float64(r.Utime.Usec+r.Stime.Usec)/1e6
}
func (r *redisRunner) profileTypedLoad(ctx context.Context, f fixture, maxRows int) error {
	r.shapes = nil
	for lo := 0; lo < len(f.Rows); {
		l, e := r.discover(ctx)
		if e != nil {
			return e
		}
		n := min(maxRows, l.HashRows, l.Values/len(f.Cols), len(f.Rows)-lo)
		if n < 1 {
			return errors.New("budgets cannot fit row")
		}
		var p []byte
		for {
			p = typedPayloadDirect(f, lo, lo+n)
			if len(p)+keysBytes(lo, lo+n) <= l.Bytes {
				break
			}
			n /= 2
			if n < 1 {
				return errors.New("row exceeds byte budget")
			}
		}
		args := []any{"ARROW.HSET.TYPED", p}
		for i := lo; i < lo+n; i++ {
			args = append(args, key(i))
		}
		v, e := r.c.Do(ctx, args...).Result()
		if e != nil {
			return e
		}
		a, ok := v.([]any)
		if !ok || len(a) != 4 || a[0] != int64(n) || a[1] != "ok" {
			return fmt.Errorf("typed receipt %v", v)
		}
		r.shapes = append(r.shapes, commandShape{"ARROW.HSET.TYPED", n, len(p) + keysBytes(lo, lo+n)})
		lo += n
	}
	return nil
}

func runProfile(args []string) error {
	fs := flag.NewFlagSet("profile", flag.ContinueOnError)
	engine := fs.String("engine", "", "redis or postgresql")
	mode := fs.String("mode", "module-typed", "path")
	n := fs.Int("rows", 10000, "row count")
	stage := fs.String("stage", "load", "load or read")
	iterations := fs.Int("iterations", 10, "operations")
	outdir := fs.String("out-dir", "", "new profile directory")
	variant := fs.String("variant", "baseline", "diagnostic variant")
	cpu := fs.Bool("cpu-profile", true, "CPU sampling with phase labels")
	alloc := fs.Bool("alloc-profile", true, "cumulative allocation snapshots before/after first operation")
	exclusive := fs.Bool("exclusive-fixture", false, "disposable database")
	readyfile := fs.String("ready-file", "", "sanitized readiness JSON")
	gofile := fs.String("go-file", "", "wait until controller creates file")
	control := fs.String("perf-control", "", "perf control FIFO")
	ack := fs.String("perf-ack", "", "perf acknowledgment FIFO")
	statControl := fs.String("perf-stat-control", "", "second perf control FIFO")
	statAck := fs.String("perf-stat-ack", "", "second perf acknowledgment FIFO")
	pids := fs.String("server-pids-file", "", "private host PID list")
	proc := fs.String("host-proc", "/host-proc", "host proc mount")
	encoder := fs.String("encoder", "original", "original or typed")
	indexed := fs.Bool("indexed", false, "all public fields indexed")
	directRows := fs.Int("direct-max-rows", clientRows, "diagnostic typed-encoder row preference, still bounded by discovery")
	neighborRate := fs.Int("neighbor-get-rate", 0, "fixed offered GET requests/s on a separate connection (0 disables)")
	neighborIdle := fs.Duration("neighbor-get-idle", time.Second, "idle GET sample duration before each measured load")
	hashMemory := fs.Int("hash-memory-samples", 0, "evenly spaced HASHes inspected after each measured load (0 disables)")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if !*exclusive || *n < 1 || *iterations < 1 || *outdir == "" || *directRows < 1 || *directRows > 16384 {
		return errors.New("requires exclusive fixture, positive rows/iterations and output directory")
	}
	if *neighborRate < 0 || *neighborRate > 2000 || *neighborIdle <= 0 || *neighborIdle > 30*time.Second ||
		*hashMemory < 0 || *hashMemory > 1000 {
		return errors.New("invalid neighbor GET rate/idle duration or HASH memory sample count")
	}
	if (*neighborRate > 0 || *hashMemory > 0) && (*stage != "load" || *engine != "redis" || *mode != "module-typed") {
		return errors.New("neighbor GET and HASH memory controls require direct module-typed load")
	}
	if *stage != "load" && *stage != "read" {
		return errors.New("invalid stage")
	}
	if *encoder != "original" && *encoder != "typed" {
		return errors.New("invalid encoder")
	}
	if *encoder == "typed" && (*engine != "redis" || *mode != "module-typed") {
		return errors.New("typed control requires module-typed")
	}
	allowed := map[string]bool{"module-segment": true, "module-typed": true, "native-tx": true, "native-pipeline": true, "adbc-live": true, "adbc-unmanaged": true, "adbc-managed": true}
	if (*engine == "redis" && !allowed[*mode]) || (*engine == "postgresql" && *mode != "postgresql-copy-binary") || (*engine != "redis" && *engine != "postgresql") {
		return errors.New("invalid engine/mode")
	}
	if *mode == "module-segment" && *indexed {
		return errors.New("module-segment does not publish a Search index")
	}
	if (*statControl == "") != (*statAck == "") {
		return errors.New("perf stat control and ack must be paired")
	}
	if (*control == "") != (*ack == "") {
		return errors.New("perf control and ack must be paired")
	}
	if e := os.MkdirAll(*outdir, 0700); e != nil {
		return e
	}
	journal, e := os.OpenFile(filepath.Join(*outdir, "operations.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer journal.Close()
	j := json.NewEncoder(journal)
	ctx := context.Background()
	rr := &redisRunner{}
	pr := pgRunner{}
	var backendPID int64
	if *engine == "redis" {
		o, e := redis.ParseURL(os.Getenv("REDIS_URL"))
		if e != nil {
			return e
		}
		if o.TLSConfig != nil || o.Username == "" || o.Password == "" {
			return errors.New("direct plaintext URI and explicit credentials required")
		}
		o.Protocol = 3
		o.MaxRetries = -1
		o.PoolSize = 1
		o.DisableIdentity = true
		o.ReadTimeout = 2 * time.Minute
		o.WriteTimeout = 2 * time.Minute
		rr.c = redis.NewClient(o)
		defer rr.c.Close()
		cfg, e := rr.c.ConfigGet(ctx, "port").Result()
		if e != nil {
			return e
		}
		host, port, e := net.SplitHostPort(o.Addr)
		if e != nil {
			return e
		}
		if host != "127.0.0.1" || cfg["port"] != port {
			return errors.New("physical shard loopback port gate failed")
		}
		for k, w := range map[string]string{"appendonly": "yes", "appendfsync": "always"} {
			v, e := rr.c.ConfigGet(ctx, k).Result()
			if e != nil {
				return e
			}
			if v[k] != w && os.Getenv("BENCH_ALLOW_NONDURABLE_SMOKE") != "1" {
				return fmt.Errorf("durability gate %s", k)
			}
		}
		info, e := rr.c.Info(ctx, "server").Result()
		if e != nil {
			return e
		}
		for _, l := range strings.Split(info, "\n") {
			if strings.HasPrefix(l, "process_id:") {
				backendPID, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(l, "process_id:")), 10, 64)
			}
		}
	} else {
		c, e := pgx.ParseConfig(os.Getenv("PG_URL"))
		if e != nil {
			return e
		}
		if c.TLSConfig != nil || c.Host != "127.0.0.1" {
			return errors.New("direct loopback plaintext PostgreSQL required")
		}
		c.Fallbacks = nil
		pr.c, e = pgx.ConnectConfig(ctx, c)
		if e != nil {
			return e
		}
		defer pr.c.Close(ctx)
		for _, k := range []string{"fsync", "synchronous_commit", "full_page_writes"} {
			var v string
			if e := pr.c.QueryRow(ctx, "SHOW "+k).Scan(&v); e != nil {
				return e
			}
			if v != "on" && os.Getenv("BENCH_ALLOW_NONDURABLE_SMOKE") != "1" {
				return fmt.Errorf("durability gate %s", k)
			}
		}
		if e := pr.c.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&backendPID); e != nil {
			return e
		}
	}
	f := dataset(*n)
	var segment *segmentRunner
	if *mode == "module-segment" {
		segment = &segmentRunner{redis: rr}
	}
	var a *adbcRunner
	defer func() {
		if a != nil {
			a.close(context.Background())
		}
	}()
	setup := func() error {
		if a != nil {
			a.close(ctx)
			a = nil
		}
		if *engine == "postgresql" {
			return pr.reset(ctx, f, *indexed)
		}
		if strings.HasPrefix(*mode, "adbc-") {
			if e := rr.clear(ctx); e != nil {
				return e
			}
			a = &adbcRunner{}
			return a.setup(ctx, rr, f, *mode, *indexed)
		}
		return rr.reset(ctx, f, *indexed)
	}
	load := func() error {
		if segment != nil {
			return segment.load(ctx, f)
		}
		if a != nil {
			return a.load(ctx)
		}
		if *engine == "postgresql" {
			return pr.load(ctx, f)
		}
		if *encoder == "typed" {
			return rr.profileTypedLoad(ctx, f, *directRows)
		}
		_, e := rr.loadWithTypedEncoder(ctx, f, *mode, typedPayloadOriginal)
		return e
	}
	read := func() ([][]string, error) {
		if segment != nil {
			return segment.read(ctx, f)
		}
		if a != nil {
			return a.read(ctx)
		}
		if *engine == "postgresql" {
			return pr.read(ctx, f)
		}
		return rr.read(ctx, f, *mode)
	}
	validateRead := func(rows [][]string) error {
		if segment == nil {
			sortRows(rows)
		}
		return validate(f, rows)
	}
	ready := func() error {
		if a != nil {
			return a.ready(ctx)
		}
		if *engine == "redis" {
			if *indexed {
				return rr.ready(ctx, index, *n)
			}
			v, e := rr.c.DBSize(ctx).Result()
			if e != nil {
				return e
			}
			want := *n
			if segment != nil {
				want = len(segment.pages)
			}
			if v != int64(want) {
				return errors.New("row count mismatch")
			}
			return nil
		}
		var got int
		err := pr.c.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got)
		if err == nil && got != *n {
			return errors.New("row count mismatch")
		}
		return err
	}
	if e := setup(); e != nil {
		return e
	}
	if *stage == "read" {
		if e := load(); e != nil {
			return e
		}
		if e := ready(); e != nil {
			return e
		}
		rows, e := read()
		if e != nil {
			return e
		}
		if e = validateRead(rows); e != nil {
			return e
		}
	}
	if *readyfile != "" {
		b, _ := json.Marshal(map[string]any{"engine": *engine, "mode": *mode, "stage": *stage, "namespace_backend_pid": backendPID, "rows": *n})
		if e := os.WriteFile(*readyfile, b, 0600); e != nil {
			return e
		}
	}
	if *gofile != "" {
		deadline := time.Now().Add(3 * time.Minute)
		for {
			if _, e := os.Stat(*gofile); e == nil {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("controller go-file timeout")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	var cf, af *os.File
	var ar *bufio.Reader
	if *control != "" {
		cf, e = os.OpenFile(*control, os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		defer cf.Close()
		af, e = os.OpenFile(*ack, os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		defer af.Close()
		ar = bufio.NewReader(af)
	}
	perf := func(command string) error {
		if cf == nil {
			return nil
		}
		if _, e := fmt.Fprintln(cf, command); e != nil {
			return e
		}
		line, e := ar.ReadString('\n')
		if e != nil {
			return e
		}
		if !perfAcknowledgment(line) {
			return fmt.Errorf("unexpected perf acknowledgment %q", line)
		}
		return nil
	}

	if *statControl != "" {
		sc, e := os.OpenFile(*statControl, os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		defer sc.Close()
		sa, e := os.OpenFile(*statAck, os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		defer sa.Close()
		sr := bufio.NewReader(sa)
		primary := perf
		perf = func(command string) error {
			if e := primary(command); e != nil {
				return e
			}
			if _, e := fmt.Fprintln(sc, command); e != nil {
				return e
			}
			line, e := sr.ReadString('\n')
			if e != nil {
				return e
			}
			if !perfAcknowledgment(line) {
				return errors.New("unexpected perf stat acknowledgment")
			}
			return nil
		}
	}
	// CPU labels identify the operation goroutine and inherited child labels. Already-running
	// driver workers may remain unlabelled; whole-process rusage deltas are totals.
	if *cpu {
		file, e := os.Create(filepath.Join(*outdir, "cpu.pprof"))
		if e != nil {
			return e
		}
		defer file.Close()
		if e = pprof.StartCPUProfile(file); e != nil {
			return e
		}
		defer pprof.StopCPUProfile()
	}
	snapshot := func(name string) error {
		file, e := os.Create(filepath.Join(*outdir, name))
		if e != nil {
			return e
		}
		defer file.Close()
		return pprof.Lookup("allocs").WriteTo(file, 0)
	}
	for i := 0; i < *iterations; i++ {
		if i > 0 && *stage == "load" {
			if e = setup(); e != nil {
				return e
			}
		}
		runtime.GC()
		if *alloc && i == 0 {
			// MemProfile allocation data can lag two GC cycles. All forced GC is outside operations.
			runtime.GC()
			if e = snapshot("alloc-before.pprof"); e != nil {
				return e
			}
		}
		var neighbor *neighborConn
		var idleGET, busyGET neighborGETResult
		if *neighborRate > 0 {
			if e := rr.c.Set(ctx, neighborKey, neighborValue, 0).Err(); e != nil {
				return e
			}
			neighbor, e = newNeighborConn(ctx, rr.c.Options())
			if e != nil {
				return e
			}
			defer neighbor.socket.Close()
			start := time.Now()
			idle := startNeighborGET(neighbor, start, *neighborRate)
			end := start.Add(*neighborIdle)
			time.Sleep(time.Until(end))
			idle.stopAt(end)
			idleGET = idle.finish()
		}
		if e = perf("enable"); e != nil {
			return e
		}
		// Host counters bracket the operation plus local MemStats/rusage reads.
		// syscr/syscw count read/write-family calls, not fsync/fdatasync.
		before, e := profileServerCounters(*proc, *pids)
		if e != nil {
			return e
		}
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		c0 := profileCPUSeconds()
		var rows [][]string
		var opErr error
		start := time.Now()
		var concurrentGET *neighborWindow
		if neighbor != nil {
			concurrentGET = startNeighborGET(neighbor, start, *neighborRate)
		}
		pprof.Do(ctx, pprof.Labels("phase", *stage, "mode", *mode), func(ctx context.Context) {
			if *stage == "load" {
				opErr = load()
			} else {
				rows, opErr = read()
			}
		})
		end := time.Now()
		if concurrentGET != nil {
			concurrentGET.stopAt(end)
		}
		seconds := end.Sub(start).Seconds()
		cpuSeconds := profileCPUSeconds() - c0
		runtime.ReadMemStats(&m1)
		after, e := profileServerCounters(*proc, *pids)
		if e != nil {
			return e
		}
		pe := perf("disable")
		if concurrentGET != nil {
			busyGET = concurrentGET.finish()
			neighbor.socket.Close()
			if e := rr.c.Del(ctx, neighborKey).Err(); e != nil {
				return e
			}
		}
		if opErr != nil {
			return opErr
		}
		if pe != nil {
			return pe
		}
		if *alloc && i == 0 {
			runtime.GC()
			runtime.GC()
			if e = snapshot("alloc-after.pprof"); e != nil {
				return e
			}
		}
		if *stage == "load" {
			if e = ready(); e != nil {
				return e
			}
			rows, e = read()
			if e != nil {
				return e
			}
		}
		if e = validateRead(rows); e != nil {
			return e
		}
		record := map[string]any{"engine": *engine, "mode": *mode, "stage": *stage, "variant": *variant, "rows": *n, "indexed": *indexed, "iteration": i, "encoder": *encoder, "direct_row_preference": *directRows, "wall_seconds": seconds, "client_cpu_seconds": cpuSeconds, "client_allocated_bytes": m1.TotalAlloc - m0.TotalAlloc, "client_allocations": m1.Mallocs - m0.Mallocs, "server_counters": counterDelta(before, after), "digest": digest(rows), "validated": true, "diagnostic_only": true, "cpu_profile": *cpu, "alloc_profile": *alloc}
		if *engine == "redis" {
			l, e := rr.c.Do(ctx, "ARROW.LIMITS", prefix+"limits").Text()
			if e != nil {
				return e
			}
			record["effective_module_limits"] = json.RawMessage(l)
		}
		if concurrentGET != nil {
			record["neighbor_get_idle"] = idleGET
			record["neighbor_get_during_load"] = busyGET
		}
		if *hashMemory > 0 {
			memory, e := sampleHashMemory(ctx, rr.c, *n, *hashMemory)
			if e != nil {
				return e
			}
			record["hash_memory"] = memory
		}
		if segment != nil {
			record["storage"] = "immutable-typed-segments"
			record["segment_load_commands"] = segment.loadShapes
			record["segment_projection_commands"] = segment.readShapes
			record["segment_projection_reply_bytes"] = segment.replyBytes
			var storedBytes int64
			for _, page := range segment.pages {
				n, err := rr.c.MemoryUsage(ctx, page.key).Result()
				if err != nil {
					return fmt.Errorf("segment MEMORY USAGE: %w", err)
				}
				storedBytes += n
			}
			record["segment_memory_usage_bytes"] = storedBytes
		}
		if e = j.Encode(record); e != nil {
			return e
		}
		if e = journal.Sync(); e != nil {
			return e
		}
		fmt.Fprintf(os.Stderr, "profile %s %s iteration=%d wall=%.6f validated\n", *mode, *stage, i, seconds)
	}
	return nil
}

// perf may include its terminating C NUL between text acknowledgments.
func perfAcknowledgment(line string) bool {
	return strings.Trim(line, "\x00 \t\r\n") == "ack"
}
