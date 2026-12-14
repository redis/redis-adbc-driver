// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	goredis "github.com/redis/go-redis/v9"
)

// The queued FCALL preserves the pin's declared keys, namespace, TTL and
// no-retry marker. Refused or uncertain replies fail without a second command.
type queuedSnapshotValidation struct {
	pin     *snapshotPin
	command *goredis.Cmd
}

func (p *snapshotPin) queueValid(ctx context.Context, pipe goredis.Pipeliner) *queuedSnapshotValidation {
	return &queuedSnapshotValidation{pin: p, command: p.queueLeaseControl(ctx, pipe, "valid")}
}

func (p *snapshotPin) queueLeaseControl(ctx context.Context, pipe goredis.Pipeliner, op string) *goredis.Cmd {
	var args []any
	if p.reader || p.store.restrictedReader {
		keys := []any{snapshotCatalogKey, snapshotReaderDirectory, snapshotReaderPrefix + p.store.readerNamespace, snapshotCatalogKey, snapshotReaderDirectory}
		args = []any{"FCALL", redisFunctionName(snapshotReaderControl), len(keys)}
		args = append(args, keys...)
		args = append(args, op, p.store.readerNamespace, p.token, "", p.root, "120000", 0)
	} else {
		keys := []any{snapshotCatalogKey, snapshotMetadataGraph, snapshotDataQueue, snapshotCompactionQueue, snapshotCompactionCandidates}
		args = []any{"FCALL", redisFunctionName(snapshotControl), len(keys)}
		args = append(args, keys...)
		args = append(args, op, p.token, "", p.root, snapshotLease.Milliseconds(), "", "[]", len(keys), 0)
	}
	return once(ctx, pipe, args...)
}
func (q *queuedSnapshotValidation) resolve(ctx context.Context, pipelineErr error) error {
	if pipelineErr != nil {
		return wrapRedis(pipelineErr, "failed to validate statement snapshot")
	}
	if err := q.pin.validLocal(ctx); err != nil {
		return err
	}
	return q.pin.validReply(ctx, q.command)
}

// Finished SELECTs can send their final lease proof and cleanup together.
// Both calls use the same control keys and execute in order on one shard.
func (p *snapshotPin) finishMaterializedRead(ctx context.Context) error {
	if err := p.validLocal(ctx); err != nil {
		return err
	}
	pipe := p.store.client.Pipeline()
	valid := p.queueValid(ctx, pipe)
	release := p.queueLeaseControl(ctx, pipe, "release")
	_, pipelineErr := pipe.Exec(ctx)
	if n, err := release.Int(); err == nil && n == 1 && pipelineErr == nil {
		p.releaseMu.Lock()
		p.releaseAcknowledged = true
		p.releaseMu.Unlock()
	}
	// A definitive cleanup refusal leaves the original cleanup path in place.
	// A lost or unexplained pipeline reply cannot prove the lease valid.
	if valid.command.Err() == nil && sameNativeRedisError(pipelineErr, release.Err()) {
		pipelineErr = nil
	}
	return valid.resolve(ctx, pipelineErr)
}
