// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const unmanagedInsertPipelineRows = 128
const unmanagedInsertPipelineBytes = 1 << 20

// Each script touches one application key. Batches with a common nonempty Redis
// hash tag use MULTI/EXEC in the fastest profile; other batches retain arbitrary-slot pipelining. Neither
// path involves managed row fences or promises rollback. Already submitted commands
// can succeed after another command fails. Count all positive acknowledgments,
// return the first failure, and never submit another pipeline or replay this one.
func (s *store) writeUnmanagedKeyRows(ctx context.Context, meta *tableMeta, rows [][]Value) (int64, error) {
	return s.writeSourceKeyRows(ctx, meta, rows)
}

// rowCallSize is the size rowCallBytes bounds for one row-carrying Redis
// Function call: its RESP array header and each argument, with margins.
func rowCallSize(command []any) int {
	size := 32 // RESP array header and margin
	for _, arg := range command {
		size += len(fmt.Sprint(arg)) + 32
	}
	return size
}

// Live Arrow append shares the bounded source writer with unmanaged INSERT.
// Callers validate the complete conversion slice before submitting any rows.
func (s *store) writeSourceKeyRows(ctx context.Context, meta *tableMeta, rows [][]Value) (int64, error) {
	mode := "unmanaged"
	if meta.Live {
		mode = "live"
		if meta.Unmanaged || snapshotOf(ctx) != nil || !s.liveExecution {
			return 0, errorf(adbc.StatusInvalidState, "live source writes require an isolated live execution")
		}
	} else if !meta.Unmanaged {
		return 0, errorf(adbc.StatusInvalidState, "source INSERT requires an application-owned table")
	}
	ki, _ := meta.resolve(keyField)
	var written int64
	if replacement, _ := ctx.Value(unmanagedReplaceKey{}).(*unmanagedReplaceProgress); replacement == nil {
		n, err := s.writePackedSourceRows(ctx, meta, rows, false)
		if err != nil || n == int64(len(rows)) {
			return n, err
		}
		written, rows = n, rows[n:]
	}
	for start := 0; start < len(rows); {
		if meta.Live {
			if err := cancelled(ctx); err != nil {
				return written, err
			}
			if err := s.checkWritable(ctx, meta); err != nil {
				return written, err
			}
		}
		var args [][]any
		var keys []string
		bytes := 0
		for i := start; i < len(rows) && len(args) < unmanagedInsertPipelineRows; i++ {
			row := rows[i]
			command := []any{"FCALL", redisFunctionName(keyRowInsertLua), 1, row[ki].S}
			for j, c := range meta.Columns {
				if j != ki && !row[j].Null {
					command = append(command, c.field(), c.encode(row[j], c.TextFormat))
				}
			}
			size := rowCallSize(command)
			if limit := s.rowCallBytes(); size > limit {
				return written, errorf(adbc.StatusInvalidArgument, "%s INSERT row exceeds %d MiB", mode, limit>>20)
			}
			// Search on Flex INKEYS could miss the new HASH, and unmanaged Flex
			// reads would then fail on the row (see flexInkeysHashBytes). Live
			// reads keep such a HASH as a candidate (liveCandidates), so live
			// rows have no such bound, as for live SQL INSERT and UPDATE.
			if s.flexEnabled() && !meta.Live && flexHashBytes((len(command)-4)/2, functionArgBytes(command[4:])) >= flexInkeysHashBytes {
				return written, errorf(adbc.StatusInvalidArgument, "%s INSERT row reaches 8 MiB; Search on Flex FT.SEARCH INKEYS can miss such HASHes, so Flex reads could not return it", mode)
			}
			if len(args) > 0 && bytes+size > unmanagedInsertPipelineBytes {
				break
			}
			args, keys = append(args, command), append(keys, row[ki].S)
			bytes += size
		}
		rowCtx, err := unmanagedRowContext(ctx, meta, keys)
		if err != nil {
			return written, err
		}
		replacement, _ := ctx.Value(unmanagedReplaceKey{}).(*unmanagedReplaceProgress)
		if replacement != nil {
			if err := replacement.guard(ctx, keys); err != nil {
				return written, err
			}
			replacement.outcome = "unknown"
		}
		pipe := s.sourceInsertPipeline(keys)
		commands := make([]*goredis.Cmd, len(args))
		for i, command := range args {
			commands[i] = goredis.NewCmd(rowCtx, command...)
			_ = pipe.Process(rowCtx, onceCmd{commands[i]})
		}
		_, execErr := pipe.Exec(rowCtx)
		var firstErr error
		for i, command := range commands {
			n, err := command.Int()
			if err == nil && n == 1 {
				written++
				continue
			}
			if firstErr != nil {
				continue
			}
			switch {
			case err != nil:
				firstErr = wrapRedis(err, mode+" INSERT failed; source writes may be partially applied")
			case n == 0:
				firstErr = stateErrorf(stateUnique, "__key %q already exists", keys[i])
			default:
				firstErr = errorf(adbc.StatusIO, "unexpected %s INSERT acknowledgment", mode)
			}
		}
		if firstErr != nil {
			return written, firstErr
		}
		if execErr != nil {
			return written, wrapRedis(execErr, mode+" INSERT failed; source writes may be partially applied")
		}
		if replacement != nil {
			replacement.outcome = "acknowledged"
		}
		start += len(args)
	}
	return written, s.checkKeys(ctx, meta, true)
}

// Only opt into a transaction when co-location is proven from the keys. A
// single endpoint may be a sharded Software proxy; it does not prove that
// arbitrary keys can participate in one transaction. Preserve input order and
// the existing bounds rather than regrouping or retrying rejected writes.
func (s *store) sourceInsertPipeline(keys []string) goredis.Pipeliner {
	if !s.standardArrowProfile && sourceInsertTransaction(keys) {
		return s.client.TxPipeline()
	}
	return s.client.Pipeline()
}

func sourceInsertTransaction(keys []string) bool {
	if len(keys) < 2 {
		return false
	}
	tag := sourceInsertHashTag(keys[0])
	if tag == "" {
		return false
	}
	for _, key := range keys[1:] {
		if sourceInsertHashTag(key) != tag {
			return false
		}
	}
	return true
}

// Redis uses the first opening brace and the first closing brace after it;
// an empty first pair disables tagging, even if a later pair is nonempty.
func sourceInsertHashTag(key string) string {
	start := strings.IndexByte(key, '{')
	if start < 0 {
		return ""
	}
	rest := key[start+1:]
	end := strings.IndexByte(rest, '}')
	if end <= 0 {
		return ""
	}
	return rest[:end]
}
