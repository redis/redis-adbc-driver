// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"

	goredis "github.com/redis/go-redis/v9"
)

// liveTruncateBatch bounds one pipelined batch of live TRUNCATE deletions.
const liveTruncateBatch = 128

// TRUNCATE on live tables deletes their row HASHes, as DELETE without a
// predicate does, but with batched deletions instead of a scan and predicate
// recheck per row. Live and other tables cannot be truncated in one statement.
func (e *executor) tryTruncateLiveTables(ctx context.Context, st *TruncateStmt) (bool, execResult, error) {
	if !e.store.liveTables {
		return false, execResult{}, nil
	}
	type target struct {
		ref  liveRef
		name string
	}
	var live []target
	others := 0
	for _, t := range st.Tables {
		ref, name, ok, err := e.liveTableTarget(ctx, t)
		if err != nil {
			return true, execResult{}, err
		}
		if ok {
			live = append(live, target{ref, name})
		} else {
			others++
		}
	}
	if len(live) == 0 {
		return false, execResult{}, nil
	}
	if others > 0 {
		return true, execResult{}, stateErrorf(stateFeatureNotSupported, "TRUNCATE cannot combine live tables with other tables; truncate them in separate statements")
	}
	ctx, cancel := statementOperationContext(ctx, e.sess)
	defer cancel()
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	// Resolve and validate every registration before the first deletion.
	metas := make([]*tableMeta, 0, len(live))
	seen := map[string]bool{}
	for _, t := range live {
		m, err := e.store.liveTable(ctx, t.ref, t.name)
		if err != nil {
			return true, execResult{}, err
		}
		if !seen[m.prefix()] {
			seen[m.prefix()] = true
			metas = append(metas, m)
		}
	}
	for _, m := range metas {
		if _, err := e.store.truncateLiveRows(ctx, m); err != nil {
			return true, execResult{}, err
		}
	}
	return true, execResult{affected: -1}, nil
}

// truncateLiveRows deletes a live table's rows: the HASH keys directly under
// its prefix. Nested-collection and non-HASH keys stay, as for DELETE. SCAN
// pages are deleted in bounded pipelines of the same type-checked delete that
// live DELETE uses, with a registration identity check before each batch. It
// is not atomic: application writes can add rows meanwhile, a failure can
// leave earlier batches deleted, and an uncertain reply is never resent. It
// returns the acknowledged deletions, a lower bound after an error.
func (s *store) truncateLiveRows(ctx context.Context, m *tableMeta) (int64, error) {
	ks, err := (&hashConn{client: s.client}).scanKeys(ctx, m.prefix(), "hash")
	if err != nil {
		return 0, err
	}
	var deleted int64
	seen := map[string]bool{}
	uncertain := func(err error) error {
		return wrapRedis(err, fmt.Sprintf("live TRUNCATE outcome is uncertain; %d rows were acknowledged deleted before the failure (a lower bound) and are not restored", deleted))
	}
	for {
		keys, done, err := ks.next(ctx)
		if err != nil {
			return deleted, err
		}
		var rows []string
		for _, key := range keys {
			if isRowKey(m.prefix(), key) && !seen[key] {
				seen[key] = true
				rows = append(rows, key)
			}
		}
		for start := 0; start < len(rows); start += liveTruncateBatch {
			if err := cancelled(ctx); err != nil {
				return deleted, err
			}
			if err := s.checkLiveIdentity(ctx, m); err != nil {
				return deleted, err
			}
			batch := rows[start:min(start+liveTruncateBatch, len(rows))]
			pipe := s.client.Pipeline()
			cmds := make([]*goredis.Cmd, len(batch))
			for i, key := range batch {
				cmds[i] = goredis.NewCmd(ctx, "FCALL", redisFunctionName(`if redis.call('TYPE',KEYS[1]).ok ~= 'hash' then return 0 end; return redis.call('DEL',KEYS[1])`), 1, key)
				_ = pipe.Process(ctx, onceCmd{cmds[i]})
			}
			_, execErr := pipe.Exec(ctx)
			var firstErr error
			for _, cmd := range cmds {
				// 0: the row vanished or changed type meanwhile; TRUNCATE
				// leaves it as it is (a concurrent DELETE already ran).
				n, err := cmd.Int64()
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				deleted += n
			}
			if firstErr != nil {
				return deleted, uncertain(firstErr)
			}
			if execErr != nil {
				return deleted, uncertain(execErr)
			}
		}
		if done {
			break
		}
	}
	return deleted, s.checkLiveIdentity(ctx, m)
}
