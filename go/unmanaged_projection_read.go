// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"strings"
	"sync"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const unmanagedProjectionReadBytes = 1 << 20

type unmanagedProjectionRead struct {
	store              *store
	fields             []string
	bytes              int  // conservative encoded HMGET request bytes excluding its key
	prepared, fallback bool // scan-local: never cache application permissions
	workers            int  // aggregate-only grant; disjoint chunks of one owned page
}

func newUnmanagedProjectionRead(s *store, meta *tableMeta, need map[string]bool) *unmanagedProjectionRead {
	r := &unmanagedProjectionRead{store: s, bytes: 64}
	for _, c := range meta.scanColumns() {
		if !need[c.Name] {
			continue
		}
		if c.MissingThrough > 0 {
			return nil
		}
		r.fields = append(r.fields, c.field())
		r.bytes += len(c.field()) + 16
		if len(r.fields) > 256 || r.bytes > unmanagedProjectionReadBytes {
			return nil
		}
	}
	return r
}

// Every native command owns its outcome. Do not let a client retry a read after
// a lost reply and silently turn it into a later live source observation.
type unmanagedProjectionCmd struct{ goredis.Cmder }

func (unmanagedProjectionCmd) NoRetry() bool { return true }

func unmanagedProjectionPermission(err error, key string) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := native.Error()
	// ACL selectors can permit HMGET on other keys while permitting only
	// HGETALL on this key. Redis 8.8 emits either a generic key refusal or
	// the verbose user/key form. The fallback performs its own native ACL
	// check; this refusal never grants data access or unwraps an unknown.
	return unmanagedProjectionCommandPermission(err) ||
		message == "NOPERM No permissions to access a key" ||
		strings.HasPrefix(message, "NOPERM User ") && strings.HasSuffix(message, " has no permissions to access the '"+key+"' key")
}

// Only a command-wide refusal disables later HMGET reads in this scan.
// A key-specific selector refusal says nothing about permissions on other keys.
func unmanagedProjectionCommandPermission(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := native.Error()
	return message == "NOPERM this user has no permissions to run the 'hmget' command" ||
		strings.HasPrefix(message, "NOPERM User ") && strings.HasSuffix(message, " has no permissions to run the 'hmget' command")
}
func unmanagedProjectionWrongType(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	return ok && isWrongType(native)
}
func unmanagedProjectionSameNativeError(a, b error) bool {
	left, leftOK := a.(interface {
		error
		RedisError()
	})
	right, rightOK := b.(interface {
		error
		RedisError()
	})
	return leftOK && rightOK && left.Error() == right.Error()
}

// A non-NULL HMGET value (including an empty string) proves that a HASH existed
// at that atomic native read. An all-NULL vector cannot distinguish a missing
// key from an existing HASH with absent selected fields, so read that row with
// the original atomic HGETALL path. This may observe a later live row image;
// unmanaged scans do not promise a statement snapshot. Never combine the first
// vector with fields or existence from the later read: emit the complete later
// image, and let the caller recheck the existing residual predicate.
// A projected native vector owns one complete HMGET observation. Complete-image
// fallbacks remain maps and must never be combined with an earlier vector.
type unmanagedProjectionInput struct {
	values []any
	row    aggRow
}

func (r *unmanagedProjectionRead) read(ctx context.Context, keys []string) ([]aggRow, error) {
	inputs, err := r.readInputs(ctx, keys)
	if err != nil {
		return nil, err
	}
	return r.inputRows(keys, inputs), nil
}

func (r *unmanagedProjectionRead) inputRows(keys []string, inputs []unmanagedProjectionInput) []aggRow {
	out := make([]aggRow, len(inputs))
	for i, input := range inputs {
		if input.values == nil {
			out[i] = input.row
			continue
		}
		row := make(aggRow, len(r.fields)+1)
		for n, v := range input.values {
			if v != nil {
				row[r.fields[n]] = v.(string)
			}
		}
		row[keyField] = keys[i]
		out[i] = row
	}
	return out
}

func (r *unmanagedProjectionRead) nativeInputs(ctx context.Context, keys []string) ([]unmanagedProjectionInput, error) {
	rows, err := r.native(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make([]unmanagedProjectionInput, len(rows))
	for i, row := range rows {
		out[i].row = row
	}
	return out, nil
}

func (r *unmanagedProjectionRead) readInputs(ctx context.Context, keys []string) ([]unmanagedProjectionInput, error) {
	if r == nil {
		return nil, errorf(adbc.StatusInvalidState, "missing unmanaged projection reader")
	}
	for _, key := range keys {
		if !unmanagedSourceKey(key) {
			return nil, errorf(adbc.StatusInvalidArgument, "unmanaged index contains a key overlapping driver storage")
		}
	}
	if conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl); conn != nil {
		return r.nativeInputs(ctx, keys)
	}
	if workers := min(r.workers, (len(keys)+pipelineChunk-1)/pipelineChunk); workers > 1 {
		return r.parallelInputs(ctx, keys, workers)
	}
	if r.fallback || len(r.fields) == 0 {
		return r.nativeInputs(ctx, keys)
	}
	out := make([]unmanagedProjectionInput, len(keys))
	for start := 0; start < len(keys); {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		end, bytes := start, 0
		limit := pipelineChunk
		if !r.prepared {
			limit = 1
		}
		for end < len(keys) && end-start < limit {
			n := r.bytes + len(keys[end])
			if n > unmanagedProjectionReadBytes {
				break
			}
			if end > start && bytes+n > unmanagedProjectionReadBytes {
				break
			}
			bytes += n
			end++
		}
		if end == start {
			rows, err := r.nativeInputs(ctx, keys[start:start+1])
			if err != nil {
				return nil, err
			}
			out[start] = rows[0]
			start++
			continue
		}
		rows, denied, err := r.batchInputs(ctx, keys[start:end])
		if err != nil {
			return nil, err
		}
		copy(out[start:end], rows)
		r.prepared = true
		r.fallback = denied
		start = end
		if r.fallback && start < len(keys) {
			rows, err := r.nativeInputs(ctx, keys[start:])
			if err != nil {
				return nil, err
			}
			copy(out[start:], rows)
			break
		}
	}
	return out, nil
}

// Each native request observes a disjoint portion of an already discovered
// page. Join every worker before returning an error or releasing admission;
// neither an uncertain request nor any successful sibling is replayed.
func (r *unmanagedProjectionRead) parallelInputs(ctx context.Context, keys []string, workers int) ([]unmanagedProjectionInput, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int, (len(keys)+pipelineChunk-1)/pipelineChunk)
	for start := 0; start < len(keys); start += pipelineChunk {
		jobs <- start
	}
	close(jobs)
	out := make([]unmanagedProjectionInput, len(keys))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	denied := false
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := *r
			local.workers = 0
			for start := range jobs {
				if ctx.Err() != nil {
					return
				}
				end := min(start+pipelineChunk, len(keys))
				rows, err := local.readInputs(ctx, keys[start:end])
				mu.Lock()
				denied = denied || local.fallback
				if err != nil && first == nil {
					first = err
					cancel()
				}
				mu.Unlock()
				if err != nil {
					return
				}
				copy(out[start:end], rows)
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	r.prepared, r.fallback = true, denied
	return out, nil
}

func (r *unmanagedProjectionRead) batchInputs(ctx context.Context, keys []string) ([]unmanagedProjectionInput, bool, error) {
	pipe := r.store.redis(ctx).Pipeline()
	cmds := make([]*goredis.SliceCmd, len(keys))
	for i, key := range keys {
		args := make([]any, 0, 2+len(r.fields))
		args = append(args, "HMGET", key)
		for _, field := range r.fields {
			args = append(args, field)
		}
		cmd := goredis.NewSliceCmd(ctx, args...)
		cmd.SetFirstKeyPos(1)
		cmds[i] = cmd
		if err := pipe.Process(ctx, unmanagedProjectionCmd{cmd}); err != nil {
			return nil, false, wrapRedis(err, "failed to queue unmanaged projection read")
		}
	}
	_, pipelineErr := pipe.Exec(ctx)
	accounted := pipelineErr == nil
	// Inspect every reply and the outer outcome before any all-NULL/permission
	// fallback. A wrapped/joined native refusal or Nil can also carry reply loss.
	for i, cmd := range cmds {
		err := cmd.Err()
		if err == nil {
			continue
		}
		accounted = accounted || unmanagedProjectionSameNativeError(pipelineErr, err)
		if !unmanagedProjectionWrongType(err) && !unmanagedProjectionPermission(err, keys[i]) {
			return nil, false, wrapRedis(transportContextError(ctx, err), "failed to read unmanaged projection")
		}
	}
	// An accounted error is the same direct native outcome of a command
	// already checked above; a wrapped/joined outer refusal cannot match.
	if pipelineErr != nil && !accounted {
		return nil, false, wrapRedis(transportContextError(ctx, pipelineErr), "failed to read unmanaged projection pipeline")
	}
	out := make([]unmanagedProjectionInput, len(keys))
	var fallback []int
	denied := false
	for i, cmd := range cmds {
		if unmanagedProjectionWrongType(cmd.Err()) {
			continue
		}
		if unmanagedProjectionPermission(cmd.Err(), keys[i]) {
			fallback = append(fallback, i)
			denied = denied || unmanagedProjectionCommandPermission(cmd.Err())
			continue
		}
		values := cmd.Val()
		if len(values) != len(r.fields) {
			return nil, false, errorf(adbc.StatusInternal, "unexpected unmanaged projection width %d", len(values))
		}
		present := false
		for _, value := range values {
			if value == nil {
				continue
			}
			_, ok := value.(string)
			if !ok {
				return nil, false, errorf(adbc.StatusInternal, "unexpected unmanaged projection field %T", value)
			}
			present = true
		}
		if !present {
			fallback = append(fallback, i)
			continue
		}
		out[i].values = values
	}
	if len(fallback) > 0 {
		retry := make([]string, len(fallback))
		for i, n := range fallback {
			retry[i] = keys[n]
		}
		rows, err := r.nativeInputs(ctx, retry)
		if err != nil {
			return nil, false, err
		}
		for i, n := range fallback {
			out[n] = rows[i]
		}
	}
	return out, denied, nil
}

// native retains original HGETALL source semantics but checks only direct
// WRONGTYPE outcomes and accounts for the whole pipeline before returning rows.
// A large external field is copied once as a native reply, never into a Lua VM.
func (r *unmanagedProjectionRead) native(ctx context.Context, keys []string) ([]aggRow, error) {
	if conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl); conn != nil {
		return conn.readFullArrowHashes(ctx, keys, true)
	}
	out := make([]aggRow, len(keys))
	for start := 0; start < len(keys); {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		end, bytes := start, 0
		for end < len(keys) && end-start < pipelineChunk {
			n := 64 + len(keys[end])
			if end > start && bytes+n > unmanagedProjectionReadBytes {
				break
			}
			bytes += n
			end++
		}
		pipe := r.store.redis(ctx).Pipeline()
		cmds := make([]*goredis.MapStringStringCmd, end-start)
		for i, key := range keys[start:end] {
			cmd := goredis.NewMapStringStringCmd(ctx, "HGETALL", key)
			cmd.SetFirstKeyPos(1)
			cmds[i] = cmd
			if err := pipe.Process(ctx, unmanagedProjectionCmd{cmd}); err != nil {
				return nil, wrapRedis(err, "failed to queue unmanaged rows")
			}
		}
		_, pipelineErr := pipe.Exec(ctx)
		accounted := pipelineErr == nil
		for _, cmd := range cmds {
			err := cmd.Err()
			if err == nil {
				continue
			}
			accounted = accounted || unmanagedProjectionSameNativeError(pipelineErr, err)
			if !unmanagedProjectionWrongType(err) {
				return nil, wrapRedis(transportContextError(ctx, err), "failed to read unmanaged rows")
			}
		}
		if pipelineErr != nil && (!accounted || !unmanagedProjectionWrongType(pipelineErr)) {
			return nil, wrapRedis(transportContextError(ctx, pipelineErr), "failed to read unmanaged rows pipeline")
		}
		for i, cmd := range cmds {
			if unmanagedProjectionWrongType(cmd.Err()) || len(cmd.Val()) == 0 {
				continue
			}
			row := aggRow(cmd.Val())
			row[keyField] = keys[start+i]
			out[start+i] = row
		}
		start = end
	}
	return out, nil
}
