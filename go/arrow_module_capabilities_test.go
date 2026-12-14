// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// Return COMMAND INFO metadata by requested command name, rather than by its
// position. This catches independent optional capabilities sharing an index.
// The hook answers both probes without opening a Redis connection.
type arrowModuleCapabilityReplies struct {
	anti, conditional, textAny, prefixAggregate, rangeCount, missingV5 bool
	compact, joinAnti, joinDateSets                                    bool
	joinIntRanges, joinDrop, joinLocalIntegerOR, joinMixedWhere        bool
	wideProjections                                                    bool
	prefixKeys                                                         bool
	typedGroups, missingJoinExecution                                  bool
	joinMixedWherePrefix, buildBitmap                                  bool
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
			switch name {
			case "ARROW.HASHFILTER.ANTIBITMAP":
				present = h.anti
			case arrowTableJoinConditionalCommand:
				present = h.conditional
			case arrowTableJoinTextAnyCommand:
				present = h.textAny
			case arrowSegmentPrefixAggregateCommand:
				present = h.prefixAggregate
			case arrowSegmentPrefixKeysCommand:
				present = h.prefixKeys
			case arrowSegmentRangeCountCommand:
				present = h.rangeCount
			case arrowSegmentCompactKeyWitnessCommand:
				present = h.compact
			case arrowTableJoinAntiPlanCommand:
				present = h.joinAnti
			case arrowTableJoinDateSetCommand:
				present = h.joinDateSets
			case arrowTableJoinIntRangeCommand:
				present = h.joinIntRanges
			case arrowTableJoinDropCommand:
				present = h.joinDrop
			case arrowTableJoinIntegerORCommand:
				present = h.joinLocalIntegerOR
			case arrowTableJoinMixedWhereCommand:
				present = h.joinMixedWhere
			case arrowTableJoinMixedWherePrefixCommand:
				present = h.joinMixedWherePrefix
			case arrowTableJoinExecutionCommand:
				present = !h.missingJoinExecution
			case arrowTableJoinTypedGroupsCommand:
				present = h.typedGroups
			case arrowTableJoinBuildBitmapCommand:
				present = h.buildBitmap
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

func TestArrowModuleTableJoinDropCapability(t *testing.T) {
	for _, tc := range []struct {
		dateSets, intRanges, drop, localIntegerOR bool
		limit                                     int
	}{
		{true, true, true, true, 26},
		{true, true, false, true, 26},
		{false, false, true, false, 26},
		{true, true, true, true, 25},
		{true, true, true, true, 24},
		{true, true, true, true, 23},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{joinDateSets: tc.dateSets, joinIntRanges: tc.intRanges,
			joinDrop: tc.drop, joinLocalIntegerOR: tc.localIntegerOR, optionalLimit: tc.limit})
		if err := checkArrowModule(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentTableJoin || !client.segmentJoinIntegerSets ||
			client.segmentJoinDateSets != (tc.dateSets && tc.limit >= 23) ||
			client.segmentJoinIntRanges != (tc.intRanges && tc.limit >= 24) ||
			client.segmentJoinDrop != (tc.drop && tc.limit >= 25) ||
			client.segmentJoinLocalIntegerOR != (tc.localIntegerOR && tc.limit >= 26) {
			t.Fatalf("optional capabilities crossed positions with %+v: TABLEJOIN=%v v9=%v v10=%v v11=%v DROP=%v v12=%v",
				tc, client.segmentTableJoin, client.segmentJoinIntegerSets, client.segmentJoinDateSets, client.segmentJoinIntRanges, client.segmentJoinDrop, client.segmentJoinLocalIntegerOR)
		}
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

func TestArrowModuleV10DateSetCapability(t *testing.T) {
	for _, tc := range []struct {
		present bool
		limit   int
		want    bool
	}{{true, 23, true}, {false, 23, false}, {true, 22, false}} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{joinDateSets: tc.present, optionalLimit: tc.limit})
		if err := checkArrowModule(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentJoinIntegerSets || client.segmentJoinDateSets != tc.want {
			t.Fatalf("V9=%v V10=%v, want V9=true V10=%v",
				client.segmentJoinIntegerSets, client.segmentJoinDateSets, tc.want)
		}
	}
}

func TestArrowModuleMixedWhereCapability(t *testing.T) {
	for _, size := range []int{26, 27} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{joinIntRanges: true, joinDrop: true,
			joinLocalIntegerOR: true, joinMixedWhere: true, optionalLimit: size})
		if err := checkArrowModule(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentJoinIntRanges || !client.segmentJoinDrop || !client.segmentJoinLocalIntegerOR ||
			client.segmentJoinMixedWhere != (size == 27) {
			t.Fatalf("mixed WHERE changed preceding capability positions for %d entries", size)
		}
	}
}

func TestArrowModulePrefixKeysCapabilityIsIndependent(t *testing.T) {
	for _, tc := range []struct {
		keys, aggregate, mixed bool
		replyLimit             int
	}{
		{true, false, false, 29},
		{false, true, true, 29},
		{true, true, true, 28},
		{true, true, true, 18},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			prefixKeys: tc.keys, prefixAggregate: tc.aggregate, joinMixedWhere: tc.mixed, optionalLimit: tc.replyLimit,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if client.segmentPrefixKeys != (tc.keys && tc.replyLimit >= 29) ||
			client.segmentPrefixAggregate != tc.aggregate || client.segmentDecimalCohort != (tc.replyLimit >= 28) ||
			client.segmentJoinMixedWhere != (tc.mixed && tc.replyLimit >= 27) {
			t.Fatalf("wrong PREFIXKEYS/PREFIXAGG/V13 negotiation for %+v", tc)
		}
	}
}

func TestArrowModuleMixedWherePrefixCapability(t *testing.T) {
	t.Setenv(arrowMixedWherePrefixOption, "1")
	for _, tc := range []struct {
		prefix bool
		limit  int
	}{{true, 30}, {false, 30}, {true, 29}} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			joinMixedWhere: true, prefixKeys: true, joinMixedWherePrefix: tc.prefix, optionalLimit: tc.limit,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentJoinMixedWhere || !client.segmentPrefixKeys || !client.segmentDecimalCohort ||
			client.mixedWherePrefixEnabled() != (tc.prefix && tc.limit == 30) {
			t.Fatalf("wrong mixed prefix capability or preceding offsets for %+v", tc)
		}
	}
	t.Setenv(arrowMixedWherePrefixOption, "0")
	if (&directRedisClient{segmentJoinMixedWherePrefix: true}).mixedWherePrefixEnabled() {
		t.Fatal("mixed prefix capability must not enable the opt-in route alone")
	}
}

func TestArrowModuleTypedGroupCapabilityAppended(t *testing.T) {
	for _, tc := range []struct {
		limit             int
		typed, noV2, want bool
	}{
		{29, true, false, false},
		{30, true, false, false},
		{31, true, false, true},
		{31, false, false, false},
		{31, true, true, false},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			optionalLimit: tc.limit, typedGroups: tc.typed, missingJoinExecution: tc.noV2,
			joinMixedWhere: true, joinMixedWherePrefix: true, prefixKeys: true,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if !client.segmentPrefixKeys || client.segmentJoinMixedWherePrefix != (tc.limit >= 30 && !tc.noV2) ||
			client.segmentJoinTypedGroups != tc.want {
			t.Fatalf("wrong independent PREFIXKEYS, V14 or V15 slot for %+v", tc)
		}
	}
}

func TestArrowModuleBuildBitmapCapabilityAppended(t *testing.T) {
	for _, tc := range []struct {
		limit               int
		bitmap, typed, noV2 bool
		want                bool
	}{
		{31, true, true, false, false},
		{32, false, true, false, false},
		{32, true, false, false, true},
		{32, true, true, false, true},
		{32, true, true, true, false},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			optionalLimit: tc.limit, buildBitmap: tc.bitmap, typedGroups: tc.typed,
			missingJoinExecution: tc.noV2, joinMixedWherePrefix: true,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if client.segmentJoinBuildBitmap != tc.want ||
			client.segmentJoinTypedGroups != (tc.typed && !tc.noV2) ||
			client.segmentJoinMixedWherePrefix != !tc.noV2 {
			t.Fatalf("incorrect V14/V15/V16 capabilities for %+v", tc)
		}
	}
}
