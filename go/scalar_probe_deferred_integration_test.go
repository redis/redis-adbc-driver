// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type deferredScalarDescriptorReads struct {
	suffix string
	refuse bool
	cancel context.CancelFunc

	mu                     sync.Mutex
	key                    string
	gets, nativeOK, faults int
	differentKey           bool
}

// Record only GETs for the one persisted descriptor. The test intercepts the
// grouped derivative's warm direct GET after the native reply, without
// changing the session's Redis role or key grants.
func (h *deferredScalarDescriptorReads) observe(cmd goredis.Cmder, direct, received bool) error {
	if cmd.Name() != "get" || len(cmd.Args()) != 2 {
		return nil
	}
	key, ok := cmd.Args()[1].(string)
	if !ok || !strings.HasPrefix(key, snapshotPrefix+"workspace:") || !strings.HasSuffix(key, h.suffix) {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gets++
	if h.key == "" {
		h.key = key
	}
	h.differentKey = h.differentKey || h.key != key
	if !received || cmd.Err() != nil {
		return nil
	}
	h.nativeOK++
	if direct && h.refuse && h.gets == 2 && h.nativeOK == 2 && !h.differentKey {
		h.faults++
		if h.cancel != nil {
			h.cancel()
		}
		err := directRedisError("NOPERM grouped scalar derivative test refusal")
		cmd.SetErr(err)
		return err
	}
	return nil
}

func (*deferredScalarDescriptorReads) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (h *deferredScalarDescriptorReads) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		err := next(ctx, cmd)
		fault := h.observe(cmd, true, err == nil)
		if err != nil {
			return err
		}
		return fault
	}
}

func (h *deferredScalarDescriptorReads) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		err := next(ctx, cmds)
		for _, cmd := range cmds {
			_ = h.observe(cmd, false, err == nil)
		}
		return err
	}
}

func TestArrowDeferredScalarProbeDescriptorFaults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("requires a disposable Redis Software Arrow fixture")
	}
	options := retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	})
	options[OptionStringFlex] = "false"
	h := openWith(t, os.Getenv("REDIS_URI"), options)
	const fact = "it_lazy_scalar_fault_fact"
	const part = "it_lazy_scalar_fault_part"
	for _, table := range []string{fact, part} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE " + fact + " AS SELECT * FROM (VALUES (1,10),(1,20),(2,NULL),(NULL,50)) f(k,quantity)")
	h.exec("CREATE TABLE " + part + " AS SELECT * FROM (VALUES (1,'a'),(1,'b'),(2,'no'),(6,'unmatched'),(NULL,'null')) p(k,label)")
	const sql = "SELECT p.label FROM " + part + " p WHERE p.k < (SELECT AVG(quantity)*0.2 FROM " +
		fact + " WHERE k=p.k) ORDER BY p.label"
	want := []string{"a", "b"}

	t.Setenv(reuseJoinedScalarAverageOption, "1")
	t.Setenv(scalarProbeDeferredOption, "0")
	h.expectRows(sql, want...)
	t.Setenv(scalarProbeDeferredOption, "1")
	for _, tc := range []struct {
		name   string
		refuse bool
		cancel bool
		gets   int
		bound  int64
	}{
		{name: "healthy", gets: 3, bound: 1},
		{name: "grouped_descriptor_refusal", refuse: true, gets: 2},
		{name: "grouped_descriptor_cancel", refuse: true, cancel: true, gets: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			impl := stmt.(*statementImpl)
			if _, ok := impl.conn.store.client.(*directRedisClient); !ok {
				t.Fatal("fixture requires direct Redis transport")
			}
			if err := stmt.SetOption(h.ctx, OptionStringStreamResults, "false"); err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
				t.Fatal(err)
			}
			parent, cancel := context.WithCancel(h.ctx)
			defer cancel()
			ctx, transport := impl.conn.executionContext(parent)
			defer func() {
				// The test owns this execution transport and its hook.
				transport.closeClient(false)
				transport.finish()
			}()
			hook := &deferredScalarDescriptorReads{
				suffix: ":table:" + tableKeySuffix(defaultSchema, fact),
				refuse: tc.refuse,
			}
			if tc.cancel {
				hook.cancel = cancel
			}
			addTestHook(transport.client, hook)

			reader, _, err := stmt.ExecuteQuery(ctx)
			var got []string
			if err == nil {
				for reader.Next() {
					values := reader.RecordBatch().Column(0)
					for i := range values.Len() {
						got = append(got, values.ValueStr(i))
					}
				}
				err = reader.Err()
				reader.Release()
			}
			if tc.cancel {
				if !isStatus(err, adbc.StatusCancelled) || sqlState(err) != stateQueryCanceled || len(got) != 0 {
					t.Fatalf("canceled grouped descriptor returned rows or wrong status: %v, %v", got, err)
				}
			} else if err != nil || !slices.Equal(got, want) {
				t.Fatalf("expected exact ordinary rows %v, got %v, err=%v", want, got, err)
			}
			wantFaults := 0
			if tc.refuse {
				wantFaults = 1
			}
			hook.mu.Lock()
			gets, nativeOK, faults, differentKey := hook.gets, hook.nativeOK, hook.faults, hook.differentKey
			hook.mu.Unlock()
			if gets != tc.gets || nativeOK != gets || faults != wantFaults || differentKey {
				t.Fatalf("unexpected native descriptor sequence: GETs=%d successful=%d injected=%d same key=%t",
					gets, nativeOK, faults, !differentKey)
			}
			if m := impl.scanMetrics; m == nil || m.scalarProbeDerivativesDeferred.Load() != 1 ||
				m.scalarProbeDerivativesBoundOnUse.Load() != tc.bound {
				t.Fatalf("unexpected grouped derivative publication; want bound=%d", tc.bound)
			}
		})
	}
}
