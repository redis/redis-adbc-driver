package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"net"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	redis "github.com/redis/go-redis/v9"
)

type trial struct {
	Engine        string           `json:"engine"`
	Host          string           `json:"host"`
	Rows          int              `json:"rows"`
	Indexed       bool             `json:"indexed"`
	Repeat        int              `json:"repeat"`
	Warmup        bool             `json:"warmup"`
	ShapeProbe    bool             `json:"shape_probe"`
	LoadSeconds   float64          `json:"load_seconds"`
	ReadSeconds   float64          `json:"read_seconds"`
	ReadySeconds  float64          `json:"ready_seconds"`
	EncodeSeconds *float64         `json:"observable_encode_seconds,omitempty"`
	LoadBatches   []commandShape   `json:"load_batches,omitempty"`
	ReadBatches   []commandShape   `json:"read_batches,omitempty"`
	Limits        json.RawMessage  `json:"effective_module_limits,omitempty"`
	LoadCommands  map[string]int64 `json:"load_plus_ready_commands,omitempty"`
	ReadCommands  map[string]int64 `json:"read_commands,omitempty"`
	Digest        string           `json:"digest"`
	Validated     bool             `json:"validated"`
}

func sortRows(rows [][]string) {
	sort.Slice(rows, func(i, j int) bool { a, _ := strconv.Atoi(rows[i][0]); b, _ := strconv.Atoi(rows[j][0]); return a < b })
}
func run() error {
	engine := flag.String("engine", "", "redis or postgresql")
	host := flag.String("host", "local", "sanitized host alias")
	output := flag.String("output", "results.jsonl", "new result journal")
	repeats := flag.Int("repeats", 7, "measured repeats after one warmup")
	exclusive := flag.Bool("exclusive-fixture", false, "acknowledge disposable dedicated database")
	counts := flag.String("counts", "1000,10000", "total record counts")
	selected := flag.String("modes", "", "comma-separated paths")
	indexes := flag.String("indexes", "none,all", "none,all or both")
	seed := flag.Int64("seed", 20261217, "shuffle seed")
	probe := flag.Bool("shape-probe", false, "untimed request-shape verification only")
	flag.Parse()
	if !*exclusive {
		return errors.New("requires -exclusive-fixture")
	}
	if *repeats < 0 {
		return errors.New("negative repeats")
	}
	ctx := context.Background()
	rr := &redisRunner{}
	pr := pgRunner{}
	if *engine == "redis" {
		opts, err := redis.ParseURL(os.Getenv("REDIS_URL"))
		if err != nil {
			return err
		}
		if opts.TLSConfig != nil {
			return errors.New("this matched direct-loopback profile requires plaintext on both engines")
		}
		if opts.Username == "" || opts.Password == "" {
			return errors.New("explicit native shard credentials required")
		}
		opts.Protocol = 3
		opts.MaxRetries = -1
		opts.PoolSize = 1
		opts.DisableIdentity = true
		opts.ReadTimeout = 2 * time.Minute
		opts.WriteTimeout = 2 * time.Minute
		rr.c = redis.NewClient(opts)
		defer rr.c.Close()
		if err = rr.c.Ping(ctx).Err(); err != nil {
			return err
		}
		cfg, err := rr.c.ConfigGet(ctx, "port").Result()
		if err != nil {
			return fmt.Errorf("direct-shard CONFIG gate: %w", err)
		}
		_, port, err := net.SplitHostPort(opts.Addr)
		if err != nil {
			return err
		}
		if cfg["port"] != port {
			return errors.New("endpoint port does not match the physical shard listener; proxy or port mapping refused")
		}
		for k, want := range map[string]string{"appendonly": "yes", "appendfsync": "always"} {
			v, e := rr.c.ConfigGet(ctx, k).Result()
			if e != nil {
				return e
			}
			if v[k] != want && os.Getenv("BENCH_ALLOW_NONDURABLE_SMOKE") != "1" {
				return fmt.Errorf("native %s is not %s", k, want)
			}
		}
	} else if *engine == "postgresql" {
		cfg, err := pgx.ParseConfig(os.Getenv("PG_URL"))
		if err != nil {
			return err
		}
		if cfg.TLSConfig != nil {
			return errors.New("matched direct-loopback profile requires sslmode=disable")
		}
		cfg.Fallbacks = nil
		pr.c, err = pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return err
		}
		defer pr.c.Close(ctx)
		for _, setting := range []string{"fsync", "synchronous_commit", "full_page_writes"} {
			var value string
			if err = pr.c.QueryRow(ctx, "SHOW "+setting).Scan(&value); err != nil {
				return err
			}
			if value != "on" {
				return fmt.Errorf("%s is not on", setting)
			}
		}
	} else {
		return errors.New("select redis or postgresql")
	}
	file, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	modes := []string{"postgresql-copy-binary"}
	if *engine == "redis" {
		modes = []string{"native-pipeline", "native-tx", "module-typed", "adbc-live", "adbc-unmanaged", "adbc-managed"}
	}
	if *selected != "" {
		modes = strings.Split(*selected, ",")
	}
	type cell struct {
		n       int
		indexed bool
		mode    string
	}
	var cells []cell
	fixtures := map[int]fixture{}
	for _, str := range strings.Split(*counts, ",") {
		n, e := strconv.Atoi(str)
		if e != nil || n < 1 {
			return errors.New("invalid count")
		}
		fixtures[n] = dataset(n)
		for _, idx := range strings.Split(*indexes, ",") {
			if idx != "none" && idx != "all" {
				return errors.New("invalid index mode")
			}
			for _, mode := range modes {
				cells = append(cells, cell{n, idx == "all", mode})
			}
		}
	}
	fmt.Fprintf(os.Stderr, "%s %s/%s GOMAXPROCS=%d cells=%d shape_probe=%v\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), len(cells), *probe)
	rng := rand.New(rand.NewSource(*seed))
	last := *repeats
	if *probe {
		last = 0
	}
	for repeat := -1; repeat < last; repeat++ {
		rng.Shuffle(len(cells), func(i, j int) { cells[i], cells[j] = cells[j], cells[i] })
		for _, cell := range cells {
			f := fixtures[cell.n]
			t := trial{Engine: cell.mode, Host: *host, Rows: cell.n, Indexed: cell.indexed, Repeat: repeat, Warmup: repeat < 0, ShapeProbe: *probe}
			if err = func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				var a *adbcRunner
				if *engine == "redis" {
					if strings.HasPrefix(cell.mode, "adbc-") {
						if err := rr.clear(ctx); err != nil {
							return err
						}
						a = &adbcRunner{}
						defer a.close(context.Background())
						if err := a.setup(ctx, rr, f, cell.mode, cell.indexed); err != nil {
							return fmt.Errorf("ADBC setup: %w", err)
						}
					} else {
						if err := rr.reset(ctx, f, cell.indexed); err != nil {
							return err
						}
					}
					data, err := rr.c.Do(ctx, "ARROW.LIMITS", prefix+"limits").Text()
					if err != nil {
						return err
					}
					t.Limits = []byte(data)
				} else {
					if err := pr.reset(ctx, f, cell.indexed); err != nil {
						return err
					}
				}
				runtime.GC()
				var mon *shapeMonitor
				before := map[string]int64{}
				if *engine == "redis" {
					before, err = rr.stats(ctx)
					if err != nil {
						return err
					}
					if *probe {
						mon, err = rr.startMonitor(ctx)
						if err != nil {
							return err
						}
						defer mon.conn.Close()
					}
				}
				start := time.Now()
				if a != nil {
					err = a.load(ctx)
				} else if *engine == "redis" {
					var enc float64
					enc, err = rr.load(ctx, f, cell.mode)
					t.EncodeSeconds = &enc
					t.LoadBatches = append([]commandShape(nil), rr.shapes...)
				} else {
					err = pr.load(ctx, f)
				}
				t.LoadSeconds = time.Since(start).Seconds()
				if err != nil {
					return fmt.Errorf("load: %w", err)
				}
				if a != nil {
					err = a.ready(ctx)
				} else if *engine == "redis" {
					if cell.indexed {
						err = rr.ready(ctx, index, cell.n)
					} else {
						var n int64
						n, err = rr.c.DBSize(ctx).Result()
						if err == nil && n != int64(cell.n) {
							err = fmt.Errorf("native count %d", n)
						}
					}
				} else {
					var n int64
					err = pr.c.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
					if err == nil && n != int64(cell.n) {
						err = fmt.Errorf("PostgreSQL count %d", n)
					}
				}
				t.ReadySeconds = time.Since(start).Seconds()
				if err != nil {
					return fmt.Errorf("ready: %w", err)
				}
				if mon != nil {
					t.LoadBatches, err = mon.finish(ctx, rr)
					if err != nil {
						return err
					}
				}
				if *engine == "redis" {
					after, e := rr.stats(ctx)
					if e != nil {
						return e
					}
					t.LoadCommands = delta(before, after)
					before = after
				}
				if *probe && a != nil {
					mon, err = rr.startMonitor(ctx)
					if err != nil {
						return err
					}
					defer mon.conn.Close()
				} else {
					mon = nil
				}
				start = time.Now()
				var rows [][]string
				if a != nil {
					rows, err = a.read(ctx)
				} else if *engine == "redis" {
					rows, err = rr.read(ctx, f, cell.mode)
					t.ReadBatches = append([]commandShape(nil), rr.shapes...)
				} else {
					rows, err = pr.read(ctx, f)
				}
				t.ReadSeconds = time.Since(start).Seconds()
				if err != nil {
					return fmt.Errorf("read: %w", err)
				}
				if mon != nil {
					t.ReadBatches, err = mon.finish(ctx, rr)
					if err != nil {
						return err
					}
				}
				if *engine == "redis" {
					after, e := rr.stats(ctx)
					if e != nil {
						return e
					}
					t.ReadCommands = delta(before, after)
				}
				sortRows(rows)
				if err = validate(f, rows); err != nil {
					return err
				}
				t.Digest = digest(rows)
				t.Validated = true
				return nil
			}(); err != nil {
				return fmt.Errorf("%s n=%d indexed=%v repeat=%d: %w", cell.mode, cell.n, cell.indexed, repeat, err)
			}
			if err = encoder.Encode(t); err != nil {
				return err
			}
			if err = file.Sync(); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "%s n=%d indexed=%v repeat=%d load=%.6f read=%.6f validated\n", cell.mode, cell.n, cell.indexed, repeat, t.LoadSeconds, t.ReadSeconds)
		}
	}
	return nil
}
