// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"errors"
	"fmt"
	"testing"
)

func TestWideHashRefusalRequiresCompleteNativeCommandError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{arrowSearchServerError("ERR unknown command 'ARROW.HMGET.WIDE'"), true},
		{arrowSearchServerError("NOPERM no permissions to run the 'arrow.hmget.wide' command"), true},
		{arrowSearchServerError("NOPERM no permissions to run the 'hmget' command"), false},
		{arrowSearchServerError("NOPERM no permissions to access a key"), false},
		{fmt.Errorf("wrapped: %w", arrowSearchServerError("ERR unknown command 'ARROW.HMGET.WIDE'")), false},
		{errors.Join(arrowSearchServerError("ERR unknown command 'ARROW.HMGET.WIDE'"), errors.New("reply lost")), false},
	} {
		if got := wideHashCommandRefused(tc.err); got != tc.want {
			t.Fatalf("%T: %v wanted %v", tc.err, got, tc.want)
		}
	}
}

func TestTopKRefusalRequiresCompleteNativeCommandError(t *testing.T) {
	native := directRedisError("ERR Arrow segment worker queue is full")
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{native, true},
		{directRedisError("ERR unknown command 'ARROW.SEGMENT.TOPK'"), true},
		{directRedisError("NOPERM no permissions to run the 'arrow.segment.topk' command"), true},
		{directRedisError("NOPERM no permissions to access a key"), false},
		{fmt.Errorf("wrapped: %w", native), false},
		{errors.Join(native, errors.New("reply lost")), false},
	} {
		if got := arrowTopKRefused(tc.err); got != tc.want {
			t.Fatalf("%T got %v wanted %v", tc.err, got, tc.want)
		}
	}
}

func TestWideArrowProjectionDensity(t *testing.T) {
	for _, tc := range []struct {
		fields, stored int
		want           bool
	}{{12, 12, false}, {13, 13, true}, {13, 105, false}, {32, 105, false}, {64, 105, true}, {105, 105, true}, {511, 511, false}} {
		if got := wideArrowProjection(tc.fields, tc.stored); got != tc.want {
			t.Fatalf("fields=%d stored=%d got=%v", tc.fields, tc.stored, got)
		}
	}
}
