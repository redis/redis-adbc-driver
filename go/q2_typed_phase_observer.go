// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"time"
)

const q2TypedPhaseOption = "REDIS_ARROW_Q2_TYPED_PHASE_OBSERVER"
const q2TypedSQLSHA = "20de387d99e0ea6ef34cc333d29021862887e413fb29f492d6f4d79f86817d1c"

type q2TypedPhaseKey struct{}
type q2WeeklyDateScanKey struct{}

func withQ2TypedPhaseObserver(ctx context.Context, d *executionDiagnostics, sql string) context.Context {
	if d == nil || d.metricsOnly || d.stages == nil || os.Getenv(q2TypedPhaseOption) != "1" {
		return ctx
	}
	sum := sha256.Sum256([]byte(sql))
	if hex.EncodeToString(sum[:]) != q2TypedSQLSHA {
		return ctx
	}
	return context.WithValue(ctx, q2TypedPhaseKey{}, d)
}

func q2TypedPhaseObserver(ctx context.Context) *executionDiagnostics {
	if ctx == nil {
		return nil
	}
	d, _ := ctx.Value(q2TypedPhaseKey{}).(*executionDiagnostics)
	return d
}

func q2YearDateObserver(ctx context.Context, req scanRequest) *executionDiagnostics {
	d := q2TypedPhaseObserver(ctx)
	if d == nil || ctx.Value(q2WeeklyDateScanKey{}) != nil ||
		req.meta.Schema != defaultSchema || req.meta.Name != "date_dim" || req.where.none || req.meta.isMem {
		return nil
	}
	return d
}

func q2PhaseStart(d *executionDiagnostics) time.Time {
	if d != nil {
		return time.Now()
	}
	return time.Time{}
}

func emitQ2Phase(d *executionDiagnostics, kind string, fields map[string]any) {
	fields["kind"] = kind
	d.setPlan(fields)
}
