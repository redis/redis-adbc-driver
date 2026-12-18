// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"

	goredis "github.com/redis/go-redis/v9"
)

type livePointReadKey struct{}

type livePointRead struct {
	key, registration string
	reply             *goredis.Cmd
}

const arrowGuardedHashCommand = "ARROW.HGETALL.IF"

// The last registration supplies addresses and an expected image for a warm
// point read. Each read still checks the current registration and index under
// the caller's ACL before it can consume the HASH reply.
type livePointIndexHint struct {
	ref                               liveRef
	name, index, prefix, registration string
}

func (s *store) readLivePointRegistration(ctx context.Context, ref liveRef, name string, hint *livePointIndexHint) (string, *liveRecord, *goredis.Cmd, error) {
	client := s.redis(ctx)
	if _, cluster := client.(*goredis.ClusterClient); cluster {
		// Search commands on a Cluster API connection use the index's node.
		raw, record, err := s.readLiveRecord(ctx, ref, name)
		return raw, record, nil, err
	}
	pipe := client.Pipeline()
	registration := once(ctx, pipe, "HGET", ref.registry(), name)
	info := once(ctx, pipe, "FT.INFO", hint.index)
	point := ctx.Value(livePointReadKey{}).(*livePointRead)
	var row *goredis.Cmd
	var rowErr error
	if isRowKey(hint.prefix, point.key) {
		row = queueGuardedLiveHash(ctx, pipe, ref.registry(), point.key, name, hint.registration)
	}
	_, pipelineErr := pipe.Exec(ctx)
	if row != nil {
		rowErr = row.Err()
	}
	raw, readErr := registration.Text()
	if pipelineErr != nil && !(pipelineErr == goredis.Nil && readErr == goredis.Nil) &&
		!sameNativeRedisError(pipelineErr, readErr) && !sameNativeRedisError(pipelineErr, info.Err()) &&
		!sameNativeRedisError(pipelineErr, rowErr) {
		return "", nil, nil, wrapRedis(transportContextError(ctx, pipelineErr), "failed to read live registration and index")
	}
	_, record, err := decodeLiveRecord(ref, name, raw, readErr)
	if err != nil {
		return "", nil, nil, err
	}
	if record.Meta.index() != hint.index {
		// The registration changed; discard the old index observation. The
		// normal validator will check only the current index before reading rows.
		return raw, record, nil, nil
	}
	if raw == hint.registration {
		point.reply = row
		point.registration = raw
	}
	return raw, record, info, nil
}

// An explicit point SELECT from the built-in live schema uses only the live
// registration and the application HASH. Keep any statement that could resolve
// managed catalog objects, or participate in a shared snapshot, on the regular path.
func (e *executor) livePointSelect(ctx context.Context, stmt Stmt) bool {
	if !e.store.liveTables || e.store.restrictedReader || e.rbac != nil ||
		e.retained != nil || e.store.hasSharedReadView() || sharedSnapshotScope(ctx) ||
		snapshotOperationRequestOf(ctx) != nil || e.currentCatalog() != catalogName ||
		e.store.tempSchema() != tempAlias {
		return false
	}
	sel, key := simplePointSelect(stmt)
	return sel != nil && key == keyField && sel.From.Schema == liveSchema &&
		(sel.From.Catalog == "" || sel.From.Catalog == catalogName)
}

func (e *executor) executeLivePointSelect(ctx context.Context, ps ParsedStmt, params []Value, types []ColType, so *streamOpts) (execResult, error) {
	ctx, cancel := statementOperationContext(ctx, e.sess)
	point := &livePointRead{}
	if value, ok := pointPredicateValue(ps.Stmt.(*SelectStmt), params); ok && value.T == typeString {
		point.key = value.S
	}
	ctx = context.WithValue(ctx, livePointReadKey{}, point)
	res, err := e.executeResolved(ctx, ps, params, types, so)
	if r, ok := res.stream.(*streamReader); err == nil && ok {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			r.Release()
			cancel()
			return execResult{}, errorf(adbc.StatusCancelled, "live stream closed during execution")
		}
		r.snapshotCancel = cancel
		r.snapshotStop = context.AfterFunc(ctx, func() { r.closeWith(cancelled(ctx)) })
		r.mu.Unlock()
	} else {
		cancel()
	}
	return res, err
}

// The module checks live registration identity and captures the authoritative
// HASH in one shard command. Ineligible routes use the ordinary identity checks.
func (s *store) tryGuardedLivePoint(ctx context.Context, meta *tableMeta, keys []string) ([]aggRow, bool, error) {
	conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl)
	if conn == nil || !meta.Live || len(keys) != 1 || meta.liveRegistrationImage == "" ||
		conn.arrowGuardedHashUnavailable.Load() {
		return nil, false, nil
	}
	key := keys[0]
	var reply *goredis.Cmd
	if point, _ := ctx.Value(livePointReadKey{}).(*livePointRead); point != nil && key == point.key && point.registration == meta.liveRegistrationImage {
		reply = point.reply
	}
	if reply == nil {
		reply = queueGuardedLiveHash(ctx, s.redis(ctx), liveRefOf(meta).registry(), key, meta.Name, meta.liveRegistrationImage)
	}
	if reply == nil {
		return nil, false, nil
	}
	payload, err := reply.Text()
	if err != nil {
		native, ok := err.(interface {
			error
			RedisError()
		})
		if !ok {
			return nil, true, arrowHashReadError(ctx, arrowGuardedHashCommand, err)
		}
		message := native.Error()
		switch {
		case strings.HasPrefix(strings.ToLower(message), "err unknown command 'arrow.hgetall.if'"),
			strings.HasPrefix(message, "CROSSSLOT "),
			strings.HasPrefix(message, "NOPERM ") && strings.HasSuffix(message, "'arrow.hgetall.if' command"):
			// The command did not execute. Retain compatibility with earlier
			// module versions, ACLs, and databases that route the keys separately.
			conn.arrowGuardedHashUnavailable.Store(true)
			return nil, false, nil
		case message == "ERR Arrow HASH read guard changed":
			if err := s.checkLiveIdentity(ctx, meta); err != nil {
				return nil, true, err
			}
			return nil, true, errorf(adbc.StatusInvalidState, "live registration changed during execution")
		case strings.HasPrefix(message, "WRONGTYPE "):
			return []aggRow{nil}, true, nil
		default:
			return nil, true, arrowHashReadError(ctx, arrowGuardedHashCommand, arrowSearchServerError(message))
		}
	}
	started := time.Now()
	row, err := decodeFullArrowHash(strings.NewReader(payload))
	if err != nil {
		return nil, true, arrowHashReadError(ctx, arrowGuardedHashCommand, err)
	}
	rows := 0
	if row != nil {
		row[keyField] = key
		rows = 1
	}
	recordArrowHashMetrics(ctx, false, rows, len(payload), time.Since(started))
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.guardedLivePoints.Add(1)
	}
	return []aggRow{row}, true, cancelled(ctx)
}

func queueGuardedLiveHash(ctx context.Context, client processor, registry, key, name, expected string) *goredis.Cmd {
	conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl)
	if conn == nil || conn.arrowGuardedHashUnavailable.Load() ||
		len(key)+len(registry)+len(name)+len(expected) > arrowHashScanRequestBytes {
		return nil
	}
	if conn.flex {
		direct, ok := conn.store.client.(*directRedisClient)
		if !ok || !direct.guardedHashRead {
			return nil
		}
	}
	return once(ctx, client, arrowGuardedHashCommand, registry, key, name, expected)
}
