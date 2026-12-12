// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestSegmentFusionMatchesExactDateSetAndGeneration(t *testing.T) {
	all := map[int64][]*string{1: nil, 2: nil, 3: nil}
	sparse := map[int64][]*string{1: nil, 3: nil}
	key := newSegmentDateKey("first", all)
	if key == newSegmentDateKey("first", sparse) || key == newSegmentDateKey("second", all) {
		t.Fatal("different membership or generations must use different keys")
	}
	if key != newSegmentDateKey("first", map[int64][]*string{3: nil, 1: nil, 2: nil}) {
		t.Fatal("lookup iteration order changed the key")
	}
}

func TestSegmentFusionMergesDatePartialSums(t *testing.T) {
	m := func(n, sum string) arrow.Metadata {
		return arrow.MetadataFrom(map[string]string{"redis.arrow.date_count": n, "redis.arrow.date_sum": sum})
	}
	var s segmentDateState
	if err := s.add(m("2", "99999999999999999999999999999999999999"), 3); err != nil {
		t.Fatal(err)
	}
	if err := s.add(m("1", "1"), 1); err != nil {
		t.Fatal(err)
	}
	if s.count != 3 || s.sum.String() != "100000000000000000000000000000000000000" {
		t.Fatalf("partial states were not merged exactly: %d %s", s.count, s.sum.String())
	}
	for _, invalid := range []arrow.Metadata{m("3", "1"), m("0", "1"), m("1", "bad"), {}} {
		if err := s.add(invalid, 2); err == nil {
			t.Fatal("accepted an invalid partial state")
		}
	}
}

func TestManagedSegmentReadsDefaultAndOptOut(t *testing.T) {
	ctx := context.Background()
	arrowCtx := context.WithValue(ctx, arrowReadDefaultsKey{}, true)
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "")
	if managedSegmentReadsAllowed(ctx) || !managedSegmentReadsAllowed(arrowCtx) {
		t.Fatal("automatic segment reads should require an Arrow statement")
	}
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "0")
	if managedSegmentReadsAllowed(arrowCtx) {
		t.Fatal("process opt-out did not disable automatic segment reads")
	}
}

func TestAutomaticManagedSegmentPreservesRestrictedHASHReaders(t *testing.T) {
	ctx := context.WithValue(context.Background(), arrowReadDefaultsKey{}, true)
	denied := errors.New("NOPERM this user has no permissions to run the command")
	if !automaticSegmentDenied(ctx, denied) || automaticSegmentDenied(ctx, errors.New("ERR corrupt segment")) {
		t.Fatal("automatic reads should fall back only for permissions errors")
	}
	explicit := context.WithValue(ctx, arrowComputeKey{}, true)
	if automaticSegmentDenied(explicit, denied) {
		t.Fatal("a requested compute operation should surface the permissions error")
	}
}
