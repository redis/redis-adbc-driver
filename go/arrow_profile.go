// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
)

func arrowProfileName(standard bool) string {
	if standard {
		return "standard"
	}
	return "fastest"
}

// The newest segment command set includes the managed Arrow routes that
// fastest can select automatically. Keep older modules on the earlier
// opportunistic read defaults.
func (s *store) fastestArrowProfile() bool {
	if s == nil || s.standardArrowProfile || s.restrictedReader || !s.arrowFeatureAvailable(arrowFeatureSegments) {
		return false
	}
	direct, ok := s.client.(*directRedisClient)
	return ok && direct.segmentReduce && direct.segmentProjectionWide
}

type automaticArrowComputeKey struct{}
type fastestArrowOptimizationsKey struct{}

func automaticArrowCompute(ctx context.Context) bool {
	return ctx.Value(automaticArrowComputeKey{}) != nil
}

func arrowProfileOptimization(ctx context.Context, name string) bool {
	if value := os.Getenv(name); value != "" {
		return value == "1"
	}
	return ctx != nil && ctx.Value(fastestArrowOptimizationsKey{}) != nil
}

func optionalArrowComputeRefusal(err error) bool {
	native, ok := err.(arrowSearchServerError)
	return ok && (strings.HasPrefix(native.Error(), "NOPERM ") ||
		strings.HasPrefix(native.Error(), "ERR unknown command"))
}
