// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// Return COMMAND INFO metadata by requested command name, rather than by its
// position. This catches independent optional capabilities sharing an index.
// The hook answers both probes without opening a Redis connection.
type arrowModuleCapabilityReplies struct {
	anti, conditional, textAny, prefixAggregate, rangeCount, missingV5 bool
	compact, joinAnti                                                  bool
	wideProjections                                                    bool
	integerOR, mixedWhere                                              bool
	missingJoinProjection, missingPositivePlan, missingGroupKeys       bool
	optionalCommands                                                   []string
	optionalLimit                                                      int
	calls                                                              int
}

func (*arrowModuleCapabilityReplies) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}
func (*arrowModuleCapabilityReplies) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *arrowModuleCapabilityReplies) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, command goredis.Cmder) error {
		args := command.Args()
		if command.Name() != "command" || len(args) < 3 || !strings.EqualFold(fmt.Sprint(args[1]), "info") {
			err := fmt.Errorf("unexpected capability probe %v", args)
			command.SetErr(err)
			return err
		}
		h.calls++
		optional := !strings.EqualFold(fmt.Sprint(args[2]), "ARROW.HMGET")
		reply := make([]any, len(args)-2)
		for i, argument := range args[2:] {
			name := strings.ToUpper(fmt.Sprint(argument))
			present := true
			if optional {
				h.optionalCommands = append(h.optionalCommands, name)
			}
			switch name {
			case arrowTableJoinProjectionCommand:
				present = !h.missingJoinProjection
			case arrowPositiveJoinPlanCommand:
				present = !h.missingPositivePlan
			case arrowSegmentGroupKeysCommand:
				present = !h.missingGroupKeys
			case arrowTableJoinIntegerORCommand:
				present = h.integerOR
			case arrowTableJoinMixedWhereCommand:
				present = h.mixedWhere
			case "ARROW.HASHFILTER.ANTIBITMAP":
				present = h.anti
			case arrowTableJoinConditionalCommand:
				present = h.conditional
			case arrowTableJoinTextAnyCommand:
				present = h.textAny
			case arrowSegmentPrefixAggregateCommand:
				present = h.prefixAggregate
			case arrowSegmentRangeCountCommand:
				present = h.rangeCount
			case arrowSegmentCompactKeyWitnessCommand:
				present = h.compact
			case arrowTableJoinAntiPlanCommand:
				present = h.joinAnti
			case arrowTableJoinExpressionCommand:
				present = !h.missingV5
			case arrowSegmentPutWideCommand:
				present = h.wideProjections
			}
			if present {
				reply[i] = []any{strings.ToLower(name), int64(-1), []any{"readonly"}, int64(0), int64(0), int64(0), []any{}, []any{}, []any{}, []any{}}
			}
		}
		if optional && h.optionalLimit >= 0 {
			reply = reply[:min(h.optionalLimit, len(reply))]
		}
		command.(interface{ SetVal(any) }).SetVal(reply)
		return nil
	}
}

func TestArrowModuleWideProjectionRequiresAdvertisedWriter(t *testing.T) {
	for _, wide := range []bool{false, true} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{wideProjections: wide, optionalLimit: -1})
		if err := checkArrowModule(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentReduce || client.segmentProjectionWide != wide {
			t.Fatalf("legacy projection=%t wide projection=%t, want legacy=true wide=%t",
				client.segmentReduce, client.segmentProjectionWide, wide)
		}
	}
}

func TestArrowModuleAntiJoinPlanRequiresAdvertisedVersion(t *testing.T) {
	for _, tc := range []struct {
		name      string
		version7  bool
		version8  bool
		replySize int
		want      bool
	}{
		{"both versions", true, true, 21, true},
		{"only version 7", true, false, 21, false},
		{"truncated list", true, true, 20, false},
		{"version 8 without version 7", false, true, 21, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(&arrowModuleCapabilityReplies{conditional: true, textAny: tc.version7,
				joinAnti: tc.version8, optionalLimit: tc.replySize})
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinAnti != tc.want {
				t.Fatalf("anti-join capability = %v, want %v", client.segmentJoinAnti, tc.want)
			}
		})
	}
}

func TestArrowModuleConditionalAndAntiBitmapCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		anti, conditional         bool
		limit                     int
		missingV5                 bool
		wantAnti, wantConditional bool
	}{
		{"anti only", true, false, -1, false, true, false},
		{"V6 only", false, true, -1, false, false, true},
		{"both", true, true, -1, false, true, true},
		{"neither", false, false, -1, false, false, false},
		{"old empty optional reply", true, true, 0, false, false, false},
		{"old execution reply", true, true, 8, false, false, false},
		{"old V5 reply", true, true, 13, false, false, false},
		{"old witness reply", true, true, 14, false, false, false},
		{"anti without V6 tail", true, true, 15, false, true, false},
		{"V6 requires V5", true, true, -1, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			replies := &arrowModuleCapabilityReplies{anti: tc.anti, conditional: tc.conditional,
				optionalLimit: tc.limit, missingV5: tc.missingV5}
			client.AddHook(replies)
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if replies.calls != 2 || !client.hashAggregate {
				t.Fatalf("base/optional probes not exercised: calls=%d aggregate=%v", replies.calls, client.hashAggregate)
			}
			if client.hashFilterAntiBitmap != tc.wantAnti || client.segmentJoinConditionalSums != tc.wantConditional {
				t.Fatalf("anti=%v V6=%v, want anti=%v V6=%v", client.hashFilterAntiBitmap,
					client.segmentJoinConditionalSums, tc.wantAnti, tc.wantConditional)
			}
		})
	}
}

func TestArrowModuleTextAnyCapabilityIsIndependent(t *testing.T) {
	for _, tc := range []struct {
		name             string
		conditional, any bool
		limit            int
		want             bool
	}{
		{"both", true, true, -1, true}, {"V6 only", true, false, -1, false}, {"V7 needs V6", false, true, -1, false}, {"truncated before V7", true, true, 16, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			replies := &arrowModuleCapabilityReplies{conditional: tc.conditional, textAny: tc.any, optionalLimit: tc.limit}
			client.AddHook(replies)
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinTextAny != tc.want {
				t.Fatalf("V7=%v want %v", client.segmentJoinTextAny, tc.want)
			}
		})
	}
}

func TestArrowModulePrefixAndTextAnyCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		textAny, prefix         bool
		limit                   int
		wantTextAny, wantPrefix bool
	}{
		{"both", true, true, -1, true, true},
		{"prefix only", false, true, -1, false, true},
		{"text any only", true, false, -1, true, false},
		{"neither", false, false, -1, false, false},
		{"truncated before text any", true, true, 16, false, false},
		{"truncated before prefix", true, true, 17, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			replies := &arrowModuleCapabilityReplies{conditional: true, textAny: tc.textAny,
				prefixAggregate: tc.prefix, optionalLimit: tc.limit}
			client.AddHook(replies)
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinTextAny != tc.wantTextAny || client.segmentPrefixAggregate != tc.wantPrefix {
				t.Fatalf("text any=%v prefix=%v, want text any=%v prefix=%v",
					client.segmentJoinTextAny, client.segmentPrefixAggregate, tc.wantTextAny, tc.wantPrefix)
			}
		})
	}
}

func TestArrowModuleRangeCountCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                                    string
		textAny, prefix, rangeCount             bool
		limit                                   int
		wantTextAny, wantPrefix, wantRangeCount bool
	}{
		{"all", true, true, true, -1, true, true, true},
		{"text any only", true, false, false, -1, true, false, false},
		{"prefix only", false, true, false, -1, false, true, false},
		{"range count only", false, false, true, -1, false, false, true},
		{"neither", false, false, false, -1, false, false, false},
		{"truncated before text any", true, true, true, 16, false, false, false},
		{"truncated before prefix", true, true, true, 17, true, false, false},
		{"truncated before range count", true, true, true, 18, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(&arrowModuleCapabilityReplies{conditional: true,
				textAny: tc.textAny, prefixAggregate: tc.prefix, rangeCount: tc.rangeCount, optionalLimit: tc.limit})
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinTextAny != tc.wantTextAny || client.segmentPrefixAggregate != tc.wantPrefix || client.segmentRangeCount != tc.wantRangeCount {
				t.Fatalf("text any=%v prefix=%v range count=%v, want text any=%v prefix=%v range count=%v",
					client.segmentJoinTextAny, client.segmentPrefixAggregate, client.segmentRangeCount,
					tc.wantTextAny, tc.wantPrefix, tc.wantRangeCount)
			}
		})
	}
}

func TestArrowModuleCompactWitnessAndTextAnyCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		compact, textAny         bool
		limit                    int
		wantCompact, wantTextAny bool
	}{
		{"compact only", true, false, -1, true, false},
		{"text any only", false, true, -1, false, true},
		{"both", true, true, -1, true, true},
		{"neither", false, false, -1, false, false},
		{"truncated before both", true, true, 16, false, false},
		{"truncated before compact", true, true, 17, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			replies := &arrowModuleCapabilityReplies{conditional: true, compact: tc.compact, textAny: tc.textAny, optionalLimit: tc.limit}
			client.AddHook(replies)
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentCompactKeyWitness != tc.wantCompact || client.segmentJoinTextAny != tc.wantTextAny {
				t.Fatalf("compact=%v textAny=%v, want compact=%v textAny=%v", client.segmentCompactKeyWitness, client.segmentJoinTextAny, tc.wantCompact, tc.wantTextAny)
			}
		})
	}
}

func TestArrowModuleWitnessPrefixAndTextCapabilitiesAreIndependent(t *testing.T) {
	for mask := 0; mask < 32; mask++ {
		for limit := 0; limit <= 21; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				replies := &arrowModuleCapabilityReplies{conditional: true, textAny: mask&1 != 0, prefixAggregate: mask&2 != 0, rangeCount: mask&4 != 0, compact: mask&8 != 0, joinAnti: mask&16 != 0, optionalLimit: limit}
				client := newDirectRedisClient(nil, timeouts{})
				client.AddHook(replies)
				if err := checkArrowModule(context.Background(), client); err != nil {
					t.Fatal(err)
				}
				wantText := replies.textAny && limit >= 17
				wantPrefix := replies.prefixAggregate && limit >= 18
				wantRange := replies.rangeCount && limit >= 19
				wantCompact := replies.compact && limit >= 20
				wantAnti := wantText && replies.joinAnti && limit >= 21
				if client.segmentJoinWitness != wantText || client.segmentJoinAnti != wantAnti {
					t.Fatalf("witness=%v anti=%v, want witness=%v anti=%v", client.segmentJoinWitness, client.segmentJoinAnti, wantText, wantAnti)
				}
				if client.segmentJoinTextAny != wantText || client.segmentPrefixAggregate != wantPrefix || client.segmentCompactKeyWitness != wantCompact || client.segmentRangeCount != wantRange {
					t.Fatalf("text=%v prefix=%v compact=%v range=%v, want text=%v prefix=%v compact=%v range=%v", client.segmentJoinTextAny, client.segmentPrefixAggregate, client.segmentCompactKeyWitness, client.segmentRangeCount, wantText, wantPrefix, wantCompact, wantRange)
				}
			})
		}
	}
}

func TestArrowModuleAppendsV12AndV13AfterPositiveAndGroupKeys(t *testing.T) {
	for _, tc := range []struct {
		name                                            string
		advertise                                       [2]bool
		replySize                                       int
		noProjection, noPositive, noGroupKeys           bool
		wantV12, wantV13, positive, groupKeys, bitmapV2 bool
	}{
		{name: "existing tail only", advertise: [2]bool{true, true}, replySize: 26, positive: true, groupKeys: true, bitmapV2: true},
		{name: "truncated after V12", advertise: [2]bool{true, true}, replySize: 27, wantV12: true, positive: true, groupKeys: true, bitmapV2: true},
		{name: "both versions", advertise: [2]bool{true, true}, replySize: -1, wantV12: true, wantV13: true, positive: true, groupKeys: true, bitmapV2: true},
		{name: "V12 independently", advertise: [2]bool{true, false}, replySize: -1, wantV12: true, positive: true, groupKeys: true, bitmapV2: true},
		{name: "V13 independently", advertise: [2]bool{false, true}, replySize: -1, wantV13: true, positive: true, groupKeys: true, bitmapV2: true},
		{name: "projection prerequisite", advertise: [2]bool{true, true}, replySize: -1, noProjection: true, positive: true, groupKeys: true, bitmapV2: true},
		{name: "positive independent", advertise: [2]bool{true, true}, replySize: -1, noPositive: true, wantV12: true, wantV13: true, groupKeys: true},
		{name: "group keys independent", advertise: [2]bool{true, true}, replySize: -1, noGroupKeys: true, wantV12: true, wantV13: true, positive: true, bitmapV2: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := &arrowModuleCapabilityReplies{
				integerOR: tc.advertise[0], mixedWhere: tc.advertise[1], optionalLimit: tc.replySize,
				missingJoinProjection: tc.noProjection, missingPositivePlan: tc.noPositive, missingGroupKeys: tc.noGroupKeys,
			}
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(replies)
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			tail := []string{arrowPositiveJoinPlanCommand, arrowPositiveJoinCommand, arrowSegmentGroupKeysCommand,
				arrowPositiveJoinBitmapPlanCommand, arrowTableJoinIntegerORCommand, arrowTableJoinMixedWhereCommand}
			if len(replies.optionalCommands) != 28 || !slices.Equal(replies.optionalCommands[22:], tail) {
				t.Fatalf("unexpected optional capability order: %v", replies.optionalCommands)
			}
			if client.segmentJoinLocalIntegerOR != tc.wantV12 || client.segmentJoinMixedWhere != tc.wantV13 ||
				client.segmentPositiveJoin != tc.positive || client.segmentGroupKeys != tc.groupKeys ||
				client.segmentPositiveJoinBitmap != tc.bitmapV2 {
				t.Fatalf("V12=%t V13=%t positive=%t group keys=%t positive bitmap=%t",
					client.segmentJoinLocalIntegerOR, client.segmentJoinMixedWhere, client.segmentPositiveJoin,
					client.segmentGroupKeys, client.segmentPositiveJoinBitmap)
			}
		})
	}
}
