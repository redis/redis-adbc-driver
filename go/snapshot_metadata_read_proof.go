// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strconv"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type snapshotMetadataBucketProof struct {
	proof         *goredis.SliceCmd
	count, fields *goredis.IntCmd
	entry         *goredis.StringCmd
}

func queueSnapshotMetadataBucket(ctx context.Context, pipe goredis.Pipeliner, owner, slot, suffix string) snapshotMetadataBucketProof {
	return snapshotMetadataBucketProof{
		proof:  pipe.HMGet(ctx, snapshotMetadataGraph, "n:"+owner+":"+slot, "b:"+owner+":"+slot),
		count:  pipe.HLen(ctx, snapshotMetadataBucket(owner, slot)),
		fields: pipe.ZCard(ctx, snapshotMetadataDirectory(owner, slot)),
		entry:  pipe.HGet(ctx, snapshotMetadataBucket(owner, slot), suffix),
	}
}

func (p snapshotMetadataBucketProof) result(pipelineErr error) (string, error) {
	// A joined Nil/transport error cannot establish a valid bucket or absence.
	if pipelineErr != nil && !(pipelineErr == goredis.Nil && p.entry.Err() == goredis.Nil) {
		return "", pipelineErr
	}
	for _, cmd := range []goredis.Cmder{p.proof, p.count, p.fields} {
		if err := cmd.Err(); err != nil {
			return "", err
		}
	}
	values := p.proof.Val()
	if len(values) != 2 {
		return "", errorf(adbc.StatusIO, "invalid snapshot metadata bucket proof")
	}
	expected, e := strconv.ParseInt(fmt.Sprint(values[0]), 10, 64)
	refs, r := strconv.ParseInt(fmt.Sprint(values[1]), 10, 64)
	if e != nil || r != nil || refs <= 0 || expected != p.count.Val() || expected != p.fields.Val() {
		return "", errorf(adbc.StatusIO, "snapshot metadata bucket is incomplete (valid proof=%t, expected=%d, references=%d, entries=%d, fields=%d)",
			e == nil && r == nil, expected, refs, p.count.Val(), p.fields.Val())
	}
	return p.entry.Result()
}

type snapshotMetadataValueProof struct {
	proof  *goredis.SliceCmd
	exists *goredis.IntCmd
	get    *goredis.StringCmd
}

func queueSnapshotMetadataValue(ctx context.Context, pipe goredis.Pipeliner, key string, retrieve bool) snapshotMetadataValueProof {
	p := snapshotMetadataValueProof{
		proof:  pipe.HMGet(ctx, snapshotMetadataGraph, "e:"+key, "v:"+key),
		exists: pipe.Exists(ctx, key),
	}
	if retrieve {
		p.get = pipe.Get(ctx, key)
	}
	return p
}

func (p snapshotMetadataValueProof) check(pipelineErr error) error {
	// Only a complete native GET refusal may defer to the existing proof.
	getOnly := p.get != nil && p.proof.Err() == nil && p.exists.Err() == nil && snapshotMetadataGetErrorOnly(pipelineErr, p.get.Err())
	if pipelineErr != nil && !getOnly {
		return wrapRedis(pipelineErr, "snapshot metadata object unavailable")
	}
	proof := p.proof.Val()
	if len(proof) != 2 {
		return errorf(adbc.StatusIO, "snapshot metadata object is missing or corrupt")
	}
	expected, err := strconv.ParseInt(fmt.Sprint(proof[0]), 10, 64)
	refs, referr := strconv.ParseInt(fmt.Sprint(proof[1]), 10, 64)
	if err != nil || referr != nil || refs <= 0 || expected != p.exists.Val() {
		return errorf(adbc.StatusIO, "snapshot metadata object is missing or corrupt")
	}
	if p.get != nil && p.get.Err() != nil {
		if p.get.Err() != goredis.Nil {
			return p.get.Err()
		}
		if expected != 0 {
			return errorf(adbc.StatusIO, "snapshot metadata object is missing or corrupt")
		}
	}
	return nil
}

func invalidSnapshotMetadataValueOwner() error {
	return errorf(adbc.StatusIO, "invalid snapshot metadata value identity")
}

func snapshotMetadataBatchTransportError(err error) error {
	if err != nil {
		return wrapRedis(err, "snapshot metadata batch unavailable")
	}
	return errorf(adbc.StatusIO, "snapshot metadata batch unavailable")
}

func countSnapshotMetadataBucketPipeline(ctx context.Context) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.snapshotMetadataBucketPipelines.Add(1)
	}
}

func countSnapshotMetadataValuePipeline(ctx context.Context) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.snapshotMetadataValuePipelines.Add(1)
	}
}
