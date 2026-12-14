// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type boundedSearchPairReplies struct {
	*boundedSearchCostReplies
	indexes  []string
	values   [2]any
	errs     [2]error
	batchErr error
	cancel   context.CancelFunc
	pairs    int
}

func (h *boundedSearchPairReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		h.pairs++
		if len(cmds) != 2 {
			return errors.New("expected both native probes in one dispatch")
		}
		for i, cmd := range cmds {
			index := h.indexes[i]
			once, ok := cmd.(onceCmd)
			expected := []any{"FT.SEARCH", index, "@flag:[1 1]", "NOCONTENT", "LIMIT", 0, 1, "TIMEOUT", 0, "DIALECT", 2, "WITHOUTCOUNT"}
			if !ok || !once.NoRetry() || !reflect.DeepEqual(cmd.Args(), expected) {
				return fmt.Errorf("wrong native Search envelope or retry policy for probe %d", i)
			}
			value := h.values[i]
			if value == nil && h.errs[i] == nil {
				value = []any{int64(1), h.specs[index] + "1"}
			}
			once.SetVal(value)
			once.SetErr(h.errs[i])
		}
		if h.cancel != nil {
			h.cancel()
		}
		if h.batchErr != nil {
			return h.batchErr
		}
		return firstSnapshotMetadataError(cmds...)
	}
}

func TestBoundedJoinSearchCostPipeline(t *testing.T) {
	t.Setenv(boundedJoinSearchCostOption, "1")
	t.Setenv(boundedJoinSearchPipelineOption, "1")
	const unsupported = directRedisError("ERR Unknown argument `WITHOUTCOUNT` at position 9 for <main>")
	const denied = directRedisError("NOPERM User does not have the required permissions to query the index")
	const syntax = directRedisError("ERR Syntax error")
	warning := map[string]any{"total_results": int64(1), "warning": []any{"partial"}}
	for _, tc := range []struct {
		name     string
		values   [2]any
		errs     [2]error
		batchErr error
		cancel   bool
		wantErr  string
		fallback bool
		complete int64
	}{
		{name: "both proofs", complete: 1},
		{name: "first unknown option wins over second ACL", errs: [2]error{unsupported, denied}, fallback: true, complete: 1},
		{name: "first empty wins over second warning", values: [2]any{[]any{int64(0)}, warning}, fallback: true, complete: 1},
		{name: "second unknown option", errs: [2]error{nil, unsupported}, fallback: true, complete: 1},
		{name: "first ACL wins over second unknown option", errs: [2]error{denied, unsupported}, wantErr: "NOPERM", complete: 1},
		{name: "second syntax is terminal", errs: [2]error{nil, syntax}, wantErr: "Syntax error", complete: 1},
		{name: "first warning wins over second syntax", values: [2]any{warning}, errs: [2]error{nil, syntax}, wantErr: "partial-result warning", complete: 1},
		{name: "second warning", values: [2]any{nil, warning}, wantErr: "partial-result warning", complete: 1},
		{name: "unexplained batch failure", batchErr: io.ErrUnexpectedEOF, wantErr: "unexpected EOF"},
		{name: "failed second reply", errs: [2]error{nil, io.ErrUnexpectedEOF}, wantErr: "unexpected EOF"},
		{name: "first response lost", errs: [2]error{io.ErrUnexpectedEOF, io.ErrUnexpectedEOF}, wantErr: "unexpected EOF"},
		{name: "first warning survives a later lost reply", values: [2]any{warning}, errs: [2]error{nil, io.ErrUnexpectedEOF}, wantErr: "partial-result warning"},
		{name: "first fallback survives a later lost reply", errs: [2]error{unsupported, io.ErrUnexpectedEOF}, batchErr: io.ErrUnexpectedEOF, fallback: true},
		{name: "non-native unsupported reply", errs: [2]error{errors.Join(io.ErrUnexpectedEOF, unsupported)}, wantErr: "unexpected EOF"},
		{name: "cancellation before validation", cancel: true, wantErr: "cancelled", complete: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, jp, ctx, serial, wps, metrics := boundedSearchCostFixture(t)
			client := newDirectRedisClient(nil, timeouts{})
			hook := &boundedSearchPairReplies{
				boundedSearchCostReplies: serial, values: tc.values, errs: tc.errs, batchErr: tc.batchErr,
				indexes: []string{jp.items[0].base.index(), jp.items[1].base.index()},
			}
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				hook.cancel = cancel
			}
			client.AddHook(hook)
			e.store.client = client
			steps, err := e.joinOrder(ctx, jp, wps)
			if hook.pairs != 1 || metrics.boundedJoinSearchCostProbes.Load() != 2 || metrics.boundedJoinSearchCostPipelines.Load() != tc.complete {
				t.Fatalf("pairs=%d probes=%d successful dispatches=%d err=%v", hook.pairs,
					metrics.boundedJoinSearchCostProbes.Load(), metrics.boundedJoinSearchCostPipelines.Load(), err)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || len(serial.calls) != 0 {
					t.Fatalf("expected terminal %q, got %v with serial reads %v", tc.wantErr, err, serial.calls)
				}
				return
			}
			wantFirst, wantSkipped := 1, int64(2)
			var calls []string
			if tc.fallback {
				wantFirst, wantSkipped, calls = 0, 0, []string{"false", "false"}
			}
			if err != nil || len(steps) != 2 || steps[0].item != wantFirst ||
				metrics.boundedJoinSearchCostCountsSkipped.Load() != wantSkipped || !reflect.DeepEqual(serial.calls, calls) {
				t.Fatalf("steps=%v skipped=%d serial=%v err=%v", steps, metrics.boundedJoinSearchCostCountsSkipped.Load(), serial.calls, err)
			}
		})
	}
}

func TestBoundedJoinSearchCostPipelineRequiresDirectRoute(t *testing.T) {
	t.Setenv(boundedJoinSearchCostOption, "1")
	t.Setenv(boundedJoinSearchPipelineOption, "1")
	e, jp, ctx, replies, wps, metrics := boundedSearchCostFixture(t)
	if _, err := e.joinOrder(ctx, jp, wps); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replies.calls, []string{"true", "true"}) || metrics.boundedJoinSearchCostPipelines.Load() != 0 {
		t.Fatalf("ordinary client route was changed: %v", replies.calls)
	}
}
