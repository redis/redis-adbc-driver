// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const arrowModuleInfoCommand = "ARROW.INFO"

// The module advertises the storage modes it supports. The driver validates
// the live endpoint independently before selecting a backend.
type arrowModuleInfo struct {
	ProtocolVersion int      `json:"protocol_version"`
	ModuleVersion   string   `json:"module_version"`
	StorageModes    []string `json:"storage_modes"`
	Features        []string `json:"features"`
	Limits          struct {
		HashRows     int `json:"hash_rows"`
		HashFields   int `json:"hash_fields"`
		RequestBytes int `json:"request_bytes"`
		ReplyBytes   int `json:"reply_bytes"`
	} `json:"limits"`
	raw string
}

const (
	arrowFeatureCompute      = "compute"
	arrowFeatureSegments     = "segments"
	arrowFeatureHashWrite    = "hash-write"
	arrowFeatureSearchBridge = "search-bridge"
)

func (i *arrowModuleInfo) supports(feature string) bool {
	return i != nil && slices.Contains(i.Features, feature)
}

// Flex needs an affirmative module feature report in addition to the runtime
// command checks each execution path already makes. Preserve legacy RAM behavior.
func (s *store) arrowFeatureAvailable(feature string) bool {
	if !s.flexEnabled() {
		return true
	}
	direct, ok := s.client.(*directRedisClient)
	return ok && direct.moduleInfo.supports(feature)
}

func readArrowModuleInfo(ctx context.Context, client goredis.UniversalClient) (*arrowModuleInfo, error) {
	raw, err := client.Do(ctx, arrowModuleInfoCommand).Text()
	if err != nil {
		return nil, err
	}
	var info arrowModuleInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil || info.ProtocolVersion < 1 {
		return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.INFO reply")
	}
	if info.ProtocolVersion != 1 ||
		len(info.StorageModes) != 1 || info.StorageModes[0] != "ram" && info.StorageModes[0] != "flex-v2" ||
		!slices.Contains(info.Features, "hash-read-ipc-v1") {
		return nil, errorf(adbc.StatusNotImplemented, "unsupported ARROW.INFO capabilities")
	}
	limits := info.Limits
	if info.ModuleVersion == "" || limits.HashRows < 1 || limits.HashFields < 1 || limits.RequestBytes < 1 || limits.ReplyBytes < 1 {
		return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.INFO module version or limits")
	}
	info.raw = raw
	return &info, nil
}
