// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"

	goredis "github.com/redis/go-redis/v9"
)

const snapshotJoinMetadataOption = "REDIS_ARROW_BATCH_JOIN_METADATA"
const snapshotWarmJoinMetadataOption = "REDIS_ARROW_BATCH_WARM_JOIN_METADATA"

type snapshotJoinDescriptor struct {
	slot, suffix, owner, physical string
	bucketChecked, objectChecked  bool
	raw                           string
	err                           error
}

// After the pinned root map, each cold slot can prove its bucket and resolve
// its own descriptor owner independently. The physical GETs form a second
// batch. Their results are consumed once, in normal FROM resolution order.
func (b *snapshotJoinValidation) prefetchMetadata(ctx context.Context, items []JoinClause) {
	if os.Getenv(snapshotJoinMetadataOption) != "1" {
		return
	}
	scope, s := b.scope, b.scope.store
	scope.metadataMu.Lock()
	defer scope.metadataMu.Unlock()
	m := &scope.metadata
	lookups := make([]snapshotJoinDescriptor, len(items))
	keys := make([]string, len(items))
	slots := make(map[string]bool, len(items))
	for i, item := range items {
		suffix := "table:" + tableKeySuffix(defaultSchema, item.Table.Name)
		slot := snapshotMetadataSlot(suffix)
		if slots[slot] || m.loaded[suffix] || m.bucketChecked[slot] {
			return
		}
		slots[slot] = true
		lookups[i] = snapshotJoinDescriptor{slot: slot, suffix: suffix}
		keys[i] = metaPrefix + suffix
	}
	if err := s.loadSnapshotMetadataRoot(ctx, scope); err != nil {
		b.metadata = map[string]snapshotJoinDescriptor{keys[0]: {err: err}}
		return
	}
	for i := range lookups {
		// Unknown slots or corrupt identities use ordinary resolution. In
		// particular, a missing table still gets its native absent-key GET.
		if !snapshotMetadataID(m.roots[lookups[i].slot]) {
			return
		}
	}
	b.metadata = make(map[string]snapshotJoinDescriptor, len(lookups))
	bucketPipe := s.redis(ctx).Pipeline()
	buckets := make([]snapshotMetadataBucketProof, len(lookups))
	for i, item := range lookups {
		buckets[i] = queueSnapshotMetadataBucket(ctx, bucketPipe, m.roots[item.slot], item.slot, item.suffix)
	}
	countSnapshotMetadataBucketPipeline(ctx)
	bucketCmds, bucketErr := bucketPipe.Exec(ctx)
	if !snapshotMetadataCompleteBatch(bucketCmds, len(buckets)*4, bucketErr) {
		b.metadata[keys[0]] = snapshotJoinDescriptor{err: snapshotMetadataBatchTransportError(bucketErr)}
		return
	}
	for i := range lookups {
		p := buckets[i]
		owner, err := p.result(firstSnapshotMetadataError(p.proof, p.count, p.fields, p.entry))
		if err != nil && err != goredis.Nil {
			lookups[i].err = err
			break
		}
		lookups[i].owner, lookups[i].bucketChecked = owner, true
		if owner != "" && !snapshotMetadataID(owner) {
			lookups[i].err = invalidSnapshotMetadataValueOwner()
			break
		}
	}
	valuePipe := s.redis(ctx).Pipeline()
	values := make([]snapshotMetadataValueProof, len(lookups))
	var requests int
	for i := range lookups {
		item := &lookups[i]
		if !item.bucketChecked || item.err != nil {
			break
		}
		if item.owner == "" {
			// Use the identical absent-key GET so metadata absence does
			// not bypass native command or key authorization.
			item.physical = snapshotPrefix + "absent:" + scope.id + ":" + item.suffix
			values[i].get = valuePipe.Get(ctx, item.physical)
			requests++
		} else {
			item.physical = snapshotWorkspace(item.owner) + item.suffix
			values[i] = queueSnapshotMetadataValue(ctx, valuePipe, item.physical, true)
			requests += 3
		}
	}
	if requests != 0 {
		countSnapshotMetadataValuePipeline(ctx)
		cmds, err := valuePipe.Exec(ctx)
		if !snapshotMetadataCompleteBatch(cmds, requests, err) {
			b.metadata[keys[0]] = snapshotJoinDescriptor{err: snapshotMetadataBatchTransportError(err)}
			return
		}
	}
	for i, item := range lookups {
		if item.err != nil {
			b.metadata[keys[i]] = item
			break
		}
		if !item.bucketChecked {
			break
		}
		p := values[i]
		if item.owner != "" {
			item.err = p.check(firstSnapshotMetadataError(p.proof, p.exists, p.get))
			item.objectChecked = item.err == nil
		}
		if item.err == nil {
			item.raw, item.err = p.get.Result()
		}
		b.metadata[keys[i]] = item
	}
}

// A repeated join can use the physical identities already proved on this
// pin. Reissue every native GET under the same connection and consume each
// reply at its original FROM position.
func (b *snapshotJoinValidation) prefetchWarmMetadata(ctx context.Context, items []JoinClause) bool {
	scope := b.scope
	if scope != snapshotOf(ctx) || scope.pin == nil {
		return false
	}
	scope.metadataMu.Lock()
	defer scope.metadataMu.Unlock()
	m := &scope.metadata
	if len(m.checked) < len(items) {
		return false
	}
	logical, physical := make([]string, len(items)), make([]string, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		suffix := "table:" + tableKeySuffix(defaultSchema, item.Table.Name)
		slot := snapshotMetadataSlot(suffix)
		owner := m.buckets[slot][suffix]
		if seen[suffix] || !m.loaded[suffix] || !m.bucketChecked[slot] || !snapshotMetadataID(m.roots[slot]) ||
			!snapshotMetadataID(owner) || m.reads[suffix] != owner {
			return false
		}
		seen[suffix] = true
		logical[i], physical[i] = metaPrefix+suffix, snapshotWorkspace(owner)+suffix
		if !m.checked[physical[i]] {
			return false
		}
	}
	pipe := scope.store.redis(ctx).Pipeline()
	gets := make([]*goredis.StringCmd, len(physical))
	for i, key := range physical {
		gets[i] = pipe.Get(ctx, key)
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.snapshotWarmJoinMetadataPipelines.Add(1)
		metrics.snapshotWarmJoinMetadataGets.Add(int64(len(gets)))
	}
	cmds, err := pipe.Exec(ctx)
	if !snapshotMetadataCompleteBatch(cmds, len(gets), err) {
		// A partial exchange supplies no speculative replies. The ordinary
		// reads remain authoritative for order, ACLs and transport errors.
		return false
	}
	b.metadata = make(map[string]snapshotJoinDescriptor, len(gets))
	for i, get := range gets {
		raw, err := get.Result()
		b.metadata[logical[i]] = snapshotJoinDescriptor{raw: raw, err: err}
	}
	return true
}

func (b *snapshotJoinValidation) takeMetadata(key string) (string, error, bool) {
	item, ok := b.metadata[key]
	if !ok {
		return "", nil, false
	}
	delete(b.metadata, key)
	scope := b.scope
	scope.metadataMu.Lock()
	defer scope.metadataMu.Unlock()
	m := &scope.metadata
	if item.bucketChecked {
		bucket := m.buckets[item.slot]
		if bucket == nil {
			bucket = make(map[string]string)
			m.buckets[item.slot] = bucket
		}
		if item.owner != "" {
			bucket[item.suffix] = item.owner
		}
		m.loaded[item.suffix] = true
		m.bucketChecked[item.slot] = true
		if _, ok := m.reads[item.suffix]; !ok {
			m.reads[item.suffix] = item.owner
		}
	}
	if item.objectChecked {
		m.checked[item.physical] = true
	}
	return item.raw, item.err, true
}

func firstSnapshotMetadataError(cmds ...goredis.Cmder) error {
	for _, cmd := range cmds {
		if err := cmd.Err(); err != nil {
			return err
		}
	}
	return nil
}

func snapshotMetadataCompleteBatch(cmds []goredis.Cmder, count int, pipelineErr error) bool {
	if len(cmds) != count {
		return false
	}
	type nativeError interface {
		error
		RedisError()
	}
	if pipelineErr != nil {
		first := firstSnapshotMetadataError(cmds...)
		if pipelineErr == goredis.Nil {
			if first != goredis.Nil {
				return false
			}
		} else {
			batchError, batchOK := pipelineErr.(nativeError)
			firstError, firstOK := first.(nativeError)
			if !batchOK || !firstOK || batchError.Error() != firstError.Error() {
				return false
			}
		}
	}
	for _, cmd := range cmds {
		if err := cmd.Err(); err != nil && err != goredis.Nil {
			if _, native := err.(nativeError); !native {
				return false
			}
		}
	}
	return true
}
