// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// A connection remembers the physical addresses from one committed table
// lookup. A fresh pin must select the same root before these addresses can be
// used to queue native proof reads. A decoded descriptor is used only after
// the atomic proof compares its original bytes with the current stored value.
type snapshotMetadataReadHint struct {
	root, suffix, bucketOwner, valueOwner string
	descriptor                            string
	parseOnce                             sync.Once
	parsed                                *tableMeta
}

func (hint *snapshotMetadataReadHint) pointDescriptor() *tableMeta {
	hint.parseOnce.Do(func() {
		var meta tableMeta
		if json.Unmarshal([]byte(hint.descriptor), &meta) == nil {
			hint.parsed = &meta
		}
	})
	if hint.parsed == nil {
		return nil
	}
	return cloneMeta(hint.parsed)
}

type snapshotPointMetadataKey struct{}

func (e *executor) snapshotPointMetadataContext(ctx context.Context, stmt Stmt) context.Context {
	sel, _ := simplePointSelect(stmt)
	if sel == nil || e.store.restrictedReader || e.store.hasSharedReadView() ||
		e.store.tempSchema() != tempAlias || e.currentCatalog() != catalogName {
		return ctx
	}
	schema, table, err := e.resolveTable(*sel.From)
	if err != nil || schema == liveSchema {
		return ctx
	}
	hint := e.store.metadataReadHint.Load()
	if hint == nil || strings.TrimPrefix(metaKey(schema, table), metaPrefix) != hint.suffix {
		return ctx
	}
	return context.WithValue(ctx, snapshotPointMetadataKey{}, hint)
}

type snapshotQueuedMetadataHint struct {
	hint        *snapshotMetadataReadHint
	slot, key   string
	root        *goredis.MapStringStringCmd
	bucket      snapshotMetadataBucketProof
	value       snapshotMetadataValueProof
	pipelineErr error
}

func (hint *snapshotMetadataReadHint) queue(ctx context.Context, pipe goredis.Pipeliner) *snapshotQueuedMetadataHint {
	slot := snapshotMetadataSlot(hint.suffix)
	key := snapshotWorkspace(hint.valueOwner) + hint.suffix
	return &snapshotQueuedMetadataHint{
		hint:   hint,
		slot:   slot,
		key:    key,
		root:   pipe.HGetAll(ctx, snapshotMetadataMap(hint.root)),
		bucket: queueSnapshotMetadataBucketProof(ctx, pipe, hint.bucketOwner, slot, hint.suffix),
		value:  queueSnapshotMetadataValueProof(ctx, pipe, key, true),
	}
}

// Only an explained, complete native reply from the appended proof can be
// deferred until table binding. Transport failures must fail acquisition.
func (p *snapshotQueuedMetadataHint) ownsError(err error) bool {
	for _, cmd := range []goredis.Cmder{p.root, p.bucket.references, p.bucket.count, p.bucket.names,
		p.bucket.owner, p.value.references, p.value.exists, p.value.fetched} {
		if snapshotMetadataGetErrorOnly(err, cmd.Err()) {
			return true
		}
	}
	return false
}

func (p *snapshotQueuedMetadataHint) resolve(scope *snapshotScope, read **goredis.StringCmd) (string, error) {
	hint, slot, key := p.hint, p.slot, p.key
	bucket, value, pipelineErr := p.bucket, p.value, p.pipelineErr
	roots, err := p.root.Result()
	if err != nil {
		return "", err
	}
	if err := scope.metadata.initializeRoots(roots); err != nil {
		return "", err
	}
	if roots[slot] != hint.bucketOwner {
		return "", errorf(adbc.StatusIO, "pinned snapshot metadata bucket identity changed")
	}
	// A fault in any queued command wins over a successful speculative GET.
	// Only a definite native GET error may be interpreted by the value proof.
	var bucketErr error
	if !snapshotMetadataGetErrorOnly(pipelineErr, value.fetched.Err()) {
		bucketErr = pipelineErr
	}
	owner, err := bucket.resolve(bucketErr)
	if err != nil && err != goredis.Nil {
		return "", err
	}
	if owner != hint.valueOwner {
		return "", errorf(adbc.StatusIO, "pinned snapshot metadata value identity changed")
	}
	if err := value.resolve(pipelineErr); err != nil {
		return "", err
	}
	m := &scope.metadata
	m.loaded[hint.suffix] = true
	m.reads[hint.suffix] = owner
	m.buckets[slot] = map[string]string{hint.suffix: owner}
	m.bucketChecked[slot] = true
	m.checked[key] = true
	*read = value.fetched
	return key, nil
}

type snapshotMetadataBucketProof struct {
	references   *goredis.SliceCmd
	count, names *goredis.IntCmd
	owner        *goredis.StringCmd
}

func queueSnapshotMetadataBucketProof(ctx context.Context, pipe goredis.Pipeliner, bucketOwner, slot, suffix string) snapshotMetadataBucketProof {
	return snapshotMetadataBucketProof{
		references: pipe.HMGet(ctx, snapshotMetadataGraph, "n:"+bucketOwner+":"+slot, "b:"+bucketOwner+":"+slot),
		count:      pipe.HLen(ctx, snapshotMetadataBucket(bucketOwner, slot)),
		names:      pipe.ZCard(ctx, snapshotMetadataDirectory(bucketOwner, slot)),
		owner:      pipe.HGet(ctx, snapshotMetadataBucket(bucketOwner, slot), suffix),
	}
}

func (p snapshotMetadataBucketProof) resolve(pipelineErr error) (string, error) {
	// Missing entry is the only accepted native refusal. A joined Nil and
	// transport failure cannot establish either a valid bucket or absence.
	if pipelineErr != nil && !(pipelineErr == goredis.Nil && p.owner.Err() == goredis.Nil) {
		return "", pipelineErr
	}
	for _, cmd := range []goredis.Cmder{p.references, p.count, p.names} {
		if err := cmd.Err(); err != nil {
			return "", err
		}
	}
	values := p.references.Val()
	if len(values) != 2 {
		return "", errorf(adbc.StatusIO, "invalid snapshot metadata bucket proof")
	}
	expected, countErr := strconv.ParseInt(fmt.Sprint(values[0]), 10, 64)
	refs, refsErr := strconv.ParseInt(fmt.Sprint(values[1]), 10, 64)
	if countErr != nil || refsErr != nil || refs <= 0 || expected != p.count.Val() || expected != p.names.Val() {
		return "", errorf(adbc.StatusIO, "snapshot metadata bucket is incomplete (valid proof=%t, expected=%d, references=%d, entries=%d, fields=%d)", countErr == nil && refsErr == nil, expected, refs, p.count.Val(), p.names.Val())
	}
	return p.owner.Result()
}

type snapshotMetadataValueProof struct {
	references *goredis.SliceCmd
	exists     *goredis.IntCmd
	fetched    *goredis.StringCmd
}

func queueSnapshotMetadataValueProof(ctx context.Context, pipe goredis.Pipeliner, key string, fetch bool) snapshotMetadataValueProof {
	proof := snapshotMetadataValueProof{
		references: pipe.HMGet(ctx, snapshotMetadataGraph, "e:"+key, "v:"+key),
		exists:     pipe.Exists(ctx, key),
	}
	if fetch {
		proof.fetched = pipe.Get(ctx, key)
	}
	return proof
}

func (p snapshotMetadataValueProof) resolve(pipelineErr error) error {
	// A native GET refusal cannot mask an invalid presence/reference proof.
	getOnly := p.fetched != nil && p.references.Err() == nil && p.exists.Err() == nil &&
		snapshotMetadataGetErrorOnly(pipelineErr, p.fetched.Err())
	if pipelineErr != nil && !getOnly {
		return wrapRedis(pipelineErr, "snapshot metadata object unavailable")
	}
	values := p.references.Val()
	if len(values) != 2 {
		return errorf(adbc.StatusIO, "invalid snapshot metadata object proof")
	}
	expected, presentErr := strconv.ParseInt(fmt.Sprint(values[0]), 10, 64)
	refs, refsErr := strconv.ParseInt(fmt.Sprint(values[1]), 10, 64)
	if presentErr != nil || refsErr != nil || refs <= 0 || expected != p.exists.Val() {
		return errorf(adbc.StatusIO, "snapshot metadata object is missing or corrupt")
	}
	if p.fetched != nil && p.fetched.Err() != nil {
		if p.fetched.Err() != goredis.Nil {
			return p.fetched.Err()
		}
		if expected != 0 {
			return errorf(adbc.StatusIO, "snapshot metadata object is missing or corrupt")
		}
	}
	return nil
}
