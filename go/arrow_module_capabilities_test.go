// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// Return COMMAND INFO metadata by requested command name, rather than by its
// position. This catches independent optional capabilities sharing an index.
// The hook answers both probes without opening a Redis connection.
type arrowModuleCapabilityReplies struct {
	infoJSON  string
	infoErr   error
	infoCalls int

	hashPresent, insertLimits                                                            bool
	typedFilter, segmentProject, segmentScan                                             bool
	wideHash, typedInsert, typedInsertIf, topK                                           bool
	typedHash                                                                            bool
	joinedEqual, groupedMembership, compositeIntermediate                                bool
	optionalCommands                                                                     []string
	groupKeys, prefixKeys, joinMixedWherePrefix                                          bool
	anti, conditional, textAny, prefixAggregate, rangeCount, missingV5                   bool
	compact, joinAnti, joinDrop, localIntegerOR, mixedWhere, joinDateSets, decimalCohort bool
	buildBitmap, typedGroups, missingJoinExecution                                       bool
	wideProjections                                                                      bool
	exactDistinct                                                                        bool
	intRanges, positivePlan, positiveExecute, missingProjection                          bool
	optionalLimit                                                                        int
	probeErr                                                                             error
	missingBase                                                                          string
	flexHashReads                                                                        bool
	calls                                                                                int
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
		if command.Name() == strings.ToLower(arrowModuleInfoCommand) {
			h.infoCalls++
			if h.infoErr != nil {
				command.SetErr(h.infoErr)
				return h.infoErr
			}
			command.(interface{ SetVal(any) }).SetVal(h.infoJSON)
			return nil
		}
		if command.Name() != "command" || len(args) < 3 || !strings.EqualFold(fmt.Sprint(args[1]), "info") {
			err := fmt.Errorf("unexpected capability probe %v", args)
			command.SetErr(err)
			return err
		}
		h.calls++
		if h.probeErr != nil {
			command.SetErr(h.probeErr)
			return h.probeErr
		}
		optional := !strings.EqualFold(fmt.Sprint(args[2]), "ARROW.HMGET")
		if optional {
			h.optionalCommands = nil
			for _, arg := range args[2:] {
				h.optionalCommands = append(h.optionalCommands, fmt.Sprint(arg))
			}
		}
		reply := make([]any, len(args)-2)
		for i, argument := range args[2:] {
			name := strings.ToUpper(fmt.Sprint(argument))
			present := true
			switch name {
			case arrowModuleInfoCommand:
				present = h.infoJSON != "" || h.infoErr != nil
			case "ARROW.FLEX.INFO":
				present = h.flexHashReads
			case arrowSourceProjectionCommand:
				present = h.hashPresent
			case arrowInsertLimitsCommand:
				present = h.insertLimits
			case "ARROW.HFILTER.TYPED":
				present = h.typedFilter
			case "ARROW.SEGMENT.SET.V3":
				present = h.segmentScan
			case "ARROW.SEGMENT.PROJECT":
				present = h.segmentProject
			case arrowWideHashCommand:
				present = h.wideHash
			case arrowTypedInsertCommand:
				present = h.typedInsert
			case arrowTypedInsertIfCommand:
				present = h.typedInsertIf
			case arrowSegmentTopKCommand:
				present = h.topK
			case arrowHashAggregateDistinctCommand:
				present = h.exactDistinct
			case "ARROW.HMGET.TYPED":
				present = h.typedHash
			case "ARROW.HFILTER.ANTIBITMAP":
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
			case arrowTableJoinDateSetCommand:
				present = h.joinDateSets
			case arrowDecimalCohortCommand:
				present = h.decimalCohort
			case arrowTableJoinJoinedEqualCommand:
				present = h.joinedEqual
			case arrowCompositeIntermediateCommand:
				present = h.compositeIntermediate
			case arrowTableJoinGroupMembershipCommand:
				present = h.groupedMembership
			case arrowTableJoinMixedWhereCommand:
				present = h.mixedWhere
			case arrowTableJoinMixedWherePrefixCommand:
				present = h.joinMixedWherePrefix
			case arrowTableJoinIntegerORCommand:
				present = h.localIntegerOR
			case arrowTableJoinDropCommand:
				present = h.joinDrop
			case arrowTableJoinExecutionCommand:
				present = !h.missingJoinExecution
			case arrowTableJoinBuildBitmapCommand:
				present = h.buildBitmap
			case arrowTableJoinTypedGroupsCommand:
				present = h.typedGroups
			case arrowTableJoinExpressionCommand:
				present = !h.missingV5
			case arrowSegmentGroupKeysCommand:
				present = h.groupKeys
			case arrowSegmentPrefixKeysCommand:
				present = h.prefixKeys
			case arrowTableJoinIntRangeCommand:
				present = h.intRanges
			case arrowPositiveJoinPlanCommand:
				present = h.positivePlan
			case arrowPositiveJoinCommand:
				present = h.positiveExecute
			case arrowTableJoinProjectionCommand:
				present = !h.missingProjection
			case arrowSegmentPutWideCommand:
				present = h.wideProjections
			}
			if present && name != h.missingBase {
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

func TestArrowModuleAutoDiscovery(t *testing.T) {
	refusal := directRedisError("NOPERM missing permission for 'command|info'")
	for _, tc := range []struct {
		name, missing string
		probeErr      error
		available     bool
		wantErr       bool
		calls         int
	}{
		{name: "present", available: true, calls: 2},
		{name: "missing HMGET", missing: "ARROW.HMGET", calls: 1},
		{name: "missing HGETALL", missing: "ARROW.HGETALL", calls: 1},
		{name: "permission denied", probeErr: refusal, calls: 1},
		{name: "command unavailable", probeErr: directRedisError("ERR unknown command 'COMMAND'"), calls: 1},
		{name: "unknown outcome", probeErr: errors.Join(refusal, errors.New("lost reply")), wantErr: true, calls: 1},
		{name: "cancelled", probeErr: context.Canceled, wantErr: true, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &arrowModuleCapabilityReplies{probeErr: tc.probeErr, missingBase: tc.missing, optionalLimit: -1, typedHash: true}
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(h)
			available, err := probeArrowModule(context.Background(), client, client, true)
			if available != tc.available || (err != nil) != tc.wantErr || h.calls != tc.calls {
				t.Fatalf("available = %v, error = %v, probe calls = %d", available, err, h.calls)
			}
			if client.typedHash != tc.available {
				t.Fatalf("optional typed HASH capability = %v, want %v", client.typedHash, tc.available)
			}
		})
	}
}

func TestArrowInfoCapabilityDiscovery(t *testing.T) {
	const info = `{"protocol_version":1,"module_version":"0.0.37","storage_modes":["flex-v2"],"features":["hash-read-ipc-v1"],"limits":{"hash_rows":4,"hash_fields":512,"request_bytes":65536,"reply_bytes":8388608}}`
	for _, tc := range []struct {
		name, report        string
		refusal             error
		legacyFlex, flex    bool
		wantInfo, wantArrow bool
		wantErr             bool
	}{
		{name: "Flex from report", report: info, flex: true, wantInfo: true, wantArrow: true},
		{name: "RAM from report", report: strings.Replace(info, "flex-v2", "ram", 1), wantInfo: true, wantArrow: true},
		{name: "unknown protocol", report: strings.Replace(info, `"protocol_version":1`, `"protocol_version":2`, 1)},
		{name: "malformed report", report: "incomplete", wantErr: true},
		{name: "restricted ACL", refusal: directRedisError("NOPERM ARROW.INFO denied"), legacyFlex: true, flex: true, wantArrow: true},
		{name: "lost reply", refusal: context.DeadlineExceeded, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := &arrowModuleCapabilityReplies{infoJSON: tc.report, infoErr: tc.refusal, flexHashReads: tc.legacyFlex, optionalLimit: -1}
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(replies)
			available, err := probeArrowModule(t.Context(), client, client, true)
			if available != tc.wantArrow || (err != nil) != tc.wantErr || client.flexHashReads != tc.flex ||
				(client.moduleInfo != nil) != tc.wantInfo || replies.infoCalls != 1 {
				t.Fatalf("available = %v, error = %v, Flex = %v, report = %+v, info calls = %d",
					available, err, client.flexHashReads, client.moduleInfo, replies.infoCalls)
			}
			if tc.wantInfo && client.moduleInfo.Limits.HashRows != 4 {
				t.Fatalf("hash row limit = %d", client.moduleInfo.Limits.HashRows)
			}
		})
	}
}

func TestArrowFlexModuleAdvertisesBaselineReads(t *testing.T) {
	replies := &arrowModuleCapabilityReplies{flexHashReads: true, typedHash: true, optionalLimit: -1}
	client := newDirectRedisClient(nil, timeouts{})
	client.AddHook(replies)
	if err := checkArrowModule(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if !client.flexHashReads || client.hashAggregate || client.segmentReduce || client.typedHash || replies.calls != 1 {
		t.Fatalf("Flex package enabled optional capabilities across %d probes", replies.calls)
	}
}

func TestArrowFlexModuleDiscoversAdditionalCommands(t *testing.T) {
	const info = `{"protocol_version":1,"module_version":"0.0.37","storage_modes":["flex-v2"],"features":["hash-read-ipc-v1","hash-write","compute","segments","search-bridge"],"limits":{"hash_rows":4,"hash_fields":512,"request_bytes":65536,"reply_bytes":8388608}}`
	replies := &arrowModuleCapabilityReplies{infoJSON: info, typedHash: true, typedInsert: true, optionalLimit: -1}
	client := newDirectRedisClient(nil, timeouts{})
	client.AddHook(replies)
	if err := checkArrowModule(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if !client.flexHashReads || !client.hashAggregate || !client.segmentReduce || !client.typedHash ||
		!client.typedInsert || !client.arrowSearchBridge || replies.calls != 2 {
		t.Fatalf("Flex module capability discovery used %d probes, want base and optional commands", replies.calls)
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

func TestArrowModulePrefixKeysCapabilityIsIndependent(t *testing.T) {
	for _, tc := range []struct {
		keys, aggregate, mixed bool
		replyLimit             int
	}{
		{true, false, false, 32},
		{false, true, true, 32},
		{true, true, true, 31},
		{true, true, true, 18},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			prefixKeys: tc.keys, prefixAggregate: tc.aggregate, mixedWhere: tc.mixed, optionalLimit: tc.replyLimit,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if client.segmentPrefixKeys != (tc.keys && tc.replyLimit >= 32) ||
			client.segmentPrefixAggregate != tc.aggregate ||
			client.segmentJoinMixedWhere != (tc.mixed && tc.replyLimit >= 31) {
			t.Fatalf("wrong PREFIXKEYS/PREFIXAGG/V13 negotiation for %+v", tc)
		}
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

func TestArrowModuleIntegerRangeAndPositiveJoinCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		ranges, plan, execute, missingProjection bool
		limit                                    int
		wantRange, wantPositive                  bool
	}{
		{"both", true, true, true, false, -1, true, true},
		{"range only", true, false, false, false, -1, true, false},
		{"positive only", false, true, true, false, -1, false, true},
		{"neither", false, false, false, false, -1, false, false},
		{"positive plan only", false, true, false, false, -1, false, false},
		{"positive execution only", false, false, true, false, -1, false, false},
		{"range requires projection", true, true, true, true, -1, false, true},
		{"truncated before positive plan", true, true, true, false, 22, false, false},
		{"truncated before positive execution", true, true, true, false, 23, false, false},
		{"truncated before range", true, true, true, false, 24, false, true},
		{"complete tail", true, true, true, false, 25, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(&arrowModuleCapabilityReplies{intRanges: tc.ranges, positivePlan: tc.plan,
				positiveExecute: tc.execute, missingProjection: tc.missingProjection, optionalLimit: tc.limit})
			if err := checkArrowModule(t.Context(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinIntRanges != tc.wantRange || client.segmentPositiveJoin != tc.wantPositive {
				t.Fatalf("range=%v positive=%v, want range=%v positive=%v", client.segmentJoinIntRanges, client.segmentPositiveJoin, tc.wantRange, tc.wantPositive)
			}
		})
	}
}

func TestArrowModuleTableJoinDropRequiresAdvertisement(t *testing.T) {
	for _, tc := range []struct {
		advertised bool
		limit      int
		want       bool
	}{{true, 26, true}, {false, 26, false}, {true, 25, false}} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{joinDrop: tc.advertised, positivePlan: true, positiveExecute: true, optionalLimit: tc.limit})
		if err := checkArrowModule(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		if got := client.segmentJoinDrop; got != tc.want || !client.segmentTableJoin || !client.segmentPositiveJoin {
			t.Fatalf("DROP capability %v, want %v, ordinary join capability %v",
				got, tc.want, client.segmentTableJoin)
		}
	}
}

func TestArrowModuleLocalIntegerORCapabilitiesAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		or, drop, missingPlan, missingExecute bool
		limit                                 int
		wantOR, wantDrop, wantPositive        bool
	}{
		{"all", true, true, false, false, 30, true, true, true},
		{"legacy tail", true, true, false, false, 29, false, true, true},
		{"without drop tail", true, true, false, false, 24, false, false, true},
		{"truncated positive pair", true, true, false, false, 23, false, false, false},
		{"integer sets tail", true, true, false, false, 22, false, false, false},
		{"without V12", false, true, false, false, 30, false, true, true},
		{"V12 only", true, false, true, true, 30, true, false, false},
		{"missing positive plan", true, true, true, false, 30, true, true, false},
		{"missing positive executor", true, true, false, true, 30, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(&arrowModuleCapabilityReplies{localIntegerOR: tc.or, joinDrop: tc.drop,
				positivePlan: !tc.missingPlan, positiveExecute: !tc.missingExecute, optionalLimit: tc.limit})
			if err := checkArrowModule(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if client.segmentJoinLocalIntegerOR != tc.wantOR || client.segmentJoinDrop != tc.wantDrop || client.segmentPositiveJoin != tc.wantPositive {
				t.Fatalf("integer OR=%v drop=%v positive=%v, want %v %v %v", client.segmentJoinLocalIntegerOR,
					client.segmentJoinDrop, client.segmentPositiveJoin, tc.wantOR, tc.wantDrop, tc.wantPositive)
			}
		})
	}
}

func TestArrowModuleMixedWhereCapabilityIsIndependent(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		for _, integerOR := range []bool{false, true} {
			for _, drop := range []bool{false, true} {
				for _, limit := range []int{23, 24, 25, 26, 27, 28, 29, 30, 31} {
					client := newDirectRedisClient(nil, timeouts{})
					client.AddHook(&arrowModuleCapabilityReplies{mixedWhere: mixed, localIntegerOR: integerOR, joinDrop: drop, positivePlan: true, positiveExecute: true, optionalLimit: limit})
					if err := checkArrowModule(context.Background(), client); err != nil {
						t.Fatal(err)
					}
					if client.segmentJoinMixedWhere != (mixed && limit >= 31) || client.segmentJoinLocalIntegerOR != (integerOR && limit >= 30) || client.segmentJoinDrop != (drop && limit >= 26) || client.segmentPositiveJoin != (limit >= 24) {
						t.Fatalf("mixed=%v integerOR=%v drop=%v limit=%d: got mixed=%v integerOR=%v drop=%v positive=%v", mixed, integerOR, drop, limit, client.segmentJoinMixedWhere, client.segmentJoinLocalIntegerOR, client.segmentJoinDrop, client.segmentPositiveJoin)
					}
				}
			}
		}
	}
}

func TestArrowModuleV10DateSetCapability(t *testing.T) {
	for _, tc := range []struct {
		present bool
		limit   int
		want    bool
	}{{true, 28, true}, {false, 28, false}, {true, 27, false}} {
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

func TestArrowModulePositiveJoinAndDateSetsAreIndependent(t *testing.T) {
	for mask := 0; mask < 512; mask++ {
		for limit := 21; limit <= 31; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				replies := &arrowModuleCapabilityReplies{positivePlan: mask&1 != 0, positiveExecute: mask&2 != 0, joinDateSets: mask&4 != 0, joinDrop: mask&8 != 0, intRanges: mask&16 != 0, decimalCohort: mask&32 != 0, localIntegerOR: mask&64 != 0, mixedWhere: mask&128 != 0, groupKeys: mask&256 != 0, optionalLimit: limit}
				client := newDirectRedisClient(nil, timeouts{})
				client.AddHook(replies)
				if err := checkArrowModule(context.Background(), client); err != nil {
					t.Fatal(err)
				}
				wantPositive := replies.positivePlan && replies.positiveExecute && limit >= 24
				wantDates := replies.joinDateSets && limit >= 28
				if client.segmentGroupKeys != (replies.groupKeys && limit >= 29) {
					t.Fatalf("group keys=%v, want %v", client.segmentGroupKeys, replies.groupKeys && limit >= 29)
				}
				if client.segmentJoinLocalIntegerOR != (replies.localIntegerOR && limit >= 30) || client.segmentJoinMixedWhere != (replies.mixedWhere && limit >= 31) {
					t.Fatalf("OR=%v mixed=%v, want OR=%v mixed=%v", client.segmentJoinLocalIntegerOR, client.segmentJoinMixedWhere, replies.localIntegerOR && limit >= 30, replies.mixedWhere && limit >= 31)
				}
				if got, want := client.segmentDecimalCohort, replies.decimalCohort && limit >= 27; got != want {
					t.Fatalf("decimal cohort=%v, want %v", got, want)
				}
				wantDrop := replies.joinDrop && limit >= 26
				wantRanges := replies.intRanges && limit >= 25
				if client.segmentJoinIntRanges != wantRanges {
					t.Fatalf("ranges=%v, want %v", client.segmentJoinIntRanges, wantRanges)
				}
				if client.segmentJoinDrop != wantDrop {
					t.Fatalf("drop=%v, want %v", client.segmentJoinDrop, wantDrop)
				}
				if client.segmentPositiveJoin != wantPositive || client.segmentJoinDateSets != wantDates || client.segmentJoinIntegerSets != (limit >= 22) {
					t.Fatalf("positive=%v dates=%v integers=%v, want positive=%v dates=%v integers=%v", client.segmentPositiveJoin, client.segmentJoinDateSets, client.segmentJoinIntegerSets, wantPositive, wantDates, limit >= 22)
				}
			})
		}
	}
}

// Probe by name so a merge cannot silently alias GROUPKEYS with positive
// semijoin or join-plan cleanup. Every shortened reply must remain safe.
func TestArrowModuleGroupKeysAndPositiveJoinCapabilitiesAreIndependent(t *testing.T) {
	for mask := 0; mask < 128; mask++ {
		for limit := 0; limit <= 29; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				replies := &arrowModuleCapabilityReplies{positivePlan: mask&1 != 0,
					positiveExecute: mask&2 != 0, groupKeys: mask&4 != 0, joinDrop: mask&8 != 0, intRanges: mask&16 != 0, decimalCohort: mask&32 != 0, joinDateSets: mask&64 != 0, optionalLimit: limit}
				client := newDirectRedisClient(nil, timeouts{})
				client.AddHook(replies)
				if err := checkArrowModule(context.Background(), client); err != nil {
					t.Fatal(err)
				}
				wantPositive := replies.positivePlan && replies.positiveExecute && limit >= 24
				wantDrop := replies.joinDrop && limit >= 26
				wantRange := replies.intRanges && limit >= 25
				wantDecimal := replies.decimalCohort && limit >= 27
				wantDates := replies.joinDateSets && limit >= 28
				if client.segmentGroupKeys != (replies.groupKeys && limit >= 29) {
					t.Fatalf("group keys=%v, want %v", client.segmentGroupKeys, replies.groupKeys && limit >= 29)
				}
				wantKeys := replies.groupKeys && limit >= 29
				if replies.calls != 2 || client.segmentPositiveJoin != wantPositive || client.segmentGroupKeys != wantKeys || client.segmentJoinDrop != wantDrop || client.segmentJoinIntRanges != wantRange || client.segmentDecimalCohort != wantDecimal || client.segmentJoinDateSets != wantDates {
					t.Fatalf("calls=%d positive=%v group keys=%v drop=%v range=%v decimal=%v dates=%v, want calls=2 positive=%v group keys=%v drop=%v range=%v decimal=%v dates=%v",
						replies.calls, client.segmentPositiveJoin, client.segmentGroupKeys, client.segmentJoinDrop, client.segmentJoinIntRanges, client.segmentDecimalCohort, client.segmentJoinDateSets, wantPositive, wantKeys, wantDrop, wantRange, wantDecimal, wantDates)
				}
			})
		}
	}
}

func TestArrowModuleGroupedJoinAndCompositeCapabilitiesAppended(t *testing.T) {
	for mask := 0; mask < 32; mask++ {
		for limit := 34; limit <= 44; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				client := newDirectRedisClient(nil, timeouts{})
				replies := &arrowModuleCapabilityReplies{
					optionalLimit: limit, joinedEqual: mask&1 != 0, buildBitmap: mask&2 != 0,
					missingProjection: mask&4 != 0, mixedWhere: true, groupedMembership: mask&8 != 0, compositeIntermediate: mask&16 != 0,
					prefixKeys: true, joinMixedWherePrefix: true, typedGroups: true,
				}
				client.AddHook(replies)
				if err := checkArrowModule(t.Context(), client); err != nil {
					t.Fatal(err)
				}
				if len(replies.optionalCommands) != 49 ||
					replies.optionalCommands[30] != arrowTableJoinMixedWhereCommand ||
					replies.optionalCommands[31] != arrowSegmentPrefixKeysCommand ||
					replies.optionalCommands[32] != arrowTableJoinMixedWherePrefixCommand ||
					replies.optionalCommands[33] != arrowTableJoinTypedGroupsCommand ||
					replies.optionalCommands[34] != arrowTableJoinBuildBitmapCommand ||
					replies.optionalCommands[35] != arrowTableJoinJoinedEqualCommand ||
					replies.optionalCommands[36] != "ARROW.HMGET.TYPED" ||
					replies.optionalCommands[37] != arrowHashAggregateDistinctCommand ||
					replies.optionalCommands[42] != arrowTableJoinGroupMembershipCommand || replies.optionalCommands[43] != arrowCompositeIntermediateCommand {
					t.Fatal("V18 disturbed the main capability order")
				}
				projection := !replies.missingProjection
				if client.segmentCompositeIntermediate != (limit >= 44 && replies.compositeIntermediate && projection) || client.segmentJoinGroupMembership != (limit >= 43 && replies.groupedMembership && projection) ||
					client.segmentJoinJoinedEqual != (limit >= 36 && replies.joinedEqual && projection) ||
					client.segmentJoinBuildBitmap != (limit >= 35 && replies.buildBitmap && projection) ||
					client.segmentJoinMixedWhere != projection || !client.segmentPrefixKeys ||
					client.segmentJoinMixedWherePrefix != projection || !client.segmentJoinTypedGroups {
					t.Fatalf("incorrect independent V16/V17/V18 or prior capabilities for %+v", replies)
				}
			})
		}
	}
}

func TestArrowModuleMixedWherePrefixCapability(t *testing.T) {
	t.Setenv(arrowMixedWherePrefixOption, "1")
	for _, tc := range []struct {
		keys, prefix      bool
		missingProjection bool
		limit             int
	}{
		{true, true, false, 33},
		{true, false, false, 33},
		{false, true, false, 33},
		{true, true, false, 32},
		{true, true, false, 31},
		{true, true, true, 33},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			mixedWhere: true, localIntegerOR: true, decimalCohort: true, groupKeys: true,
			prefixKeys: tc.keys, joinMixedWherePrefix: tc.prefix, missingProjection: tc.missingProjection, optionalLimit: tc.limit,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if client.segmentJoinMixedWhere != !tc.missingProjection || client.segmentJoinLocalIntegerOR != !tc.missingProjection ||
			!client.segmentGroupKeys || !client.segmentDecimalCohort || client.segmentPrefixKeys != (tc.keys && tc.limit >= 32) ||
			client.mixedWherePrefixEnabled(context.Background()) != (tc.prefix && !tc.missingProjection && tc.limit >= 33) {
			t.Fatalf("wrong mixed prefix capability or preceding offsets for %+v", tc)
		}
	}
	t.Setenv(arrowMixedWherePrefixOption, "0")
	if (&directRedisClient{segmentJoinMixedWherePrefix: true}).mixedWherePrefixEnabled(context.Background()) {
		t.Fatal("mixed prefix capability must not enable the opt-in route alone")
	}
}

func TestArrowModuleTypedGroupCapabilityAppended(t *testing.T) {
	for mask := 0; mask < 16; mask++ {
		for limit := 0; limit <= 34; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				replies := &arrowModuleCapabilityReplies{
					optionalLimit: limit, typedGroups: mask&1 != 0, prefixKeys: mask&2 != 0,
					joinMixedWherePrefix: mask&4 != 0, missingJoinExecution: mask&8 != 0, mixedWhere: true,
				}
				client := newDirectRedisClient(nil, timeouts{})
				client.AddHook(replies)
				if err := checkArrowModule(t.Context(), client); err != nil {
					t.Fatal(err)
				}
				wantV2 := limit >= 8 && !replies.missingJoinExecution
				if client.segmentJoinMixedWhere != (limit >= 31 && wantV2) ||
					client.segmentPrefixKeys != (limit >= 32 && replies.prefixKeys) ||
					client.segmentJoinMixedWherePrefix != (limit >= 33 && wantV2 && replies.joinMixedWherePrefix) ||
					client.segmentJoinTypedGroups != (limit >= 34 && wantV2 && replies.typedGroups) {
					t.Fatalf("wrong independent mixed WHERE, prefix or V15 capability for %+v", replies)
				}
			})
		}
	}
}

func TestArrowModuleBuildBitmapCapabilityAppended(t *testing.T) {
	for _, tc := range []struct {
		limit                    int
		bitmap, noV2, noV4, want bool
	}{
		{34, true, false, false, false},
		{35, false, false, false, false},
		{35, true, false, false, true},
		{35, true, true, false, false},
		{35, true, false, true, false},
	} {
		client := newDirectRedisClient(nil, timeouts{})
		client.AddHook(&arrowModuleCapabilityReplies{
			optionalLimit: tc.limit, buildBitmap: tc.bitmap, missingJoinExecution: tc.noV2,
			missingProjection: tc.noV4, positivePlan: true, positiveExecute: true, mixedWhere: true,
		})
		if err := checkArrowModule(t.Context(), client); err != nil {
			t.Fatal(err)
		}
		if client.segmentJoinBuildBitmap != tc.want || !client.segmentPositiveJoin ||
			client.segmentJoinMixedWhere != (!tc.noV2 && !tc.noV4) {
			t.Fatalf("incorrect independent capabilities for %+v", tc)
		}
	}
}

func TestArrowModuleTypedHashIndependentAndTruncated(t *testing.T) {
	for _, present := range []bool{false, true} {
		for _, limit := range []int{0, 35, 36, 37} {
			c := newDirectRedisClient(nil, timeouts{})
			h := &arrowModuleCapabilityReplies{typedHash: present, joinedEqual: true, optionalLimit: limit}
			c.AddHook(h)
			if err := checkArrowModule(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if c.typedHash != (present && limit >= 37) {
				t.Fatalf("typed=%t present=%t limit=%d", c.typedHash, present, limit)
			}
			if len(h.optionalCommands) != 49 || h.optionalCommands[36] != "ARROW.HMGET.TYPED" {
				t.Fatal("typed probe disturbed inventory")
			}
		}
	}
}

// Typed HASH export, DISTINCT and grouped membership must each use their
// own COMMAND INFO reply, including when an older module truncates the tail.
func TestArrowModuleTypedHashDistinctAndMembershipCapabilitiesAreIndependent(t *testing.T) {
	for mask := 0; mask < 16; mask++ {
		for limit := -1; limit <= 43; limit++ {
			t.Run(fmt.Sprintf("capabilities=%d/reply=%d", mask, limit), func(t *testing.T) {
				c := newDirectRedisClient(nil, timeouts{})
				h := &arrowModuleCapabilityReplies{typedHash: mask&1 != 0, exactDistinct: mask&2 != 0, groupedMembership: mask&4 != 0, optionalLimit: limit}
				c.AddHook(h)
				if err := checkArrowModule(t.Context(), c); err != nil {
					t.Fatal(err)
				}
				wantTyped := h.typedHash && (limit < 0 || limit >= 37)
				wantDistinct := h.exactDistinct && (limit < 0 || limit >= 38)
				wantMembership := h.groupedMembership && (limit < 0 || limit >= 43)
				if c.segmentJoinGroupMembership != wantMembership || c.typedHash != wantTyped || c.hashAggregateDistinct != wantDistinct {
					t.Fatalf("typed=%t distinct=%t membership=%t, want typed=%t distinct=%t membership=%t", c.typedHash, c.hashAggregateDistinct, c.segmentJoinGroupMembership, wantTyped, wantDistinct, wantMembership)
				}
			})
		}
	}
}

// Keep all eight optional capabilities independent when main grows the probe.
func TestArrowTailCapabilitiesAreIndependent(t *testing.T) {
	for mask := 0; mask < 256; mask++ {
		for _, limit := range []int{0, 36, 37, 38, 39, 40, 41, 42, 43, 44, -1} {
			h := &arrowModuleCapabilityReplies{typedHash: mask&16 != 0, exactDistinct: mask&32 != 0, wideHash: mask&1 != 0, typedInsert: mask&2 != 0, typedInsertIf: mask&4 != 0, topK: mask&8 != 0, groupedMembership: mask&64 != 0, compositeIntermediate: mask&128 != 0, optionalLimit: limit}
			c := newDirectRedisClient(nil, timeouts{})
			c.AddHook(h)
			if err := checkArrowModule(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			present := func(end int, enabled bool) bool { return enabled && (limit < 0 || limit >= end) }
			if c.segmentCompositeIntermediate != present(44, h.compositeIntermediate) || c.segmentJoinGroupMembership != present(43, h.groupedMembership) || c.typedHash != present(37, h.typedHash) || c.hashAggregateDistinct != present(38, h.exactDistinct) || c.hashWide != present(39, h.wideHash) || c.typedInsert != present(40, h.typedInsert) || c.typedInsertIf != present(41, h.typedInsertIf) || c.segmentTopK != present(42, h.topK) {
				t.Fatalf("mask=%d limit=%d aliased or truncated capability", mask, limit)
			}
			if len(h.optionalCommands) != 49 || h.optionalCommands[36] != "ARROW.HMGET.TYPED" || h.optionalCommands[37] != arrowHashAggregateDistinctCommand || h.optionalCommands[38] != arrowWideHashCommand || h.optionalCommands[39] != arrowTypedInsertCommand || h.optionalCommands[40] != arrowTypedInsertIfCommand || h.optionalCommands[41] != arrowSegmentTopKCommand || h.optionalCommands[42] != arrowTableJoinGroupMembershipCommand || h.optionalCommands[43] != arrowCompositeIntermediateCommand {
				t.Fatal("optional probe order changed")
			}
		}
	}
}

func TestArrowModuleTypedFilterSegmentCapabilities(t *testing.T) {
	for mask := 0; mask < 32; mask++ {
		for limit := 0; limit <= 48; limit++ {
			c := newDirectRedisClient(nil, timeouts{})
			h := &arrowModuleCapabilityReplies{typedHash: mask&1 != 0, typedFilter: mask&2 != 0, segmentProject: mask&4 != 0, segmentScan: mask&8 != 0, insertLimits: mask&16 != 0, optionalLimit: limit}
			c.AddHook(h)
			if err := checkArrowModule(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if c.typedHash != (mask&1 != 0 && limit >= 37) || c.typedFilter != (mask&2 != 0 && limit >= 45) || c.segmentProject != (mask&4 != 0 && limit >= 46) || c.segmentScan != (mask&8 != 0 && limit >= 47) || c.insertLimits != (mask&16 != 0 && limit >= 48) {
				t.Fatalf("capability overlap mask=%d limit=%d", mask, limit)
			}
			if len(h.optionalCommands) != 49 || h.optionalCommands[36] != "ARROW.HMGET.TYPED" || h.optionalCommands[43] != arrowCompositeIntermediateCommand || h.optionalCommands[44] != "ARROW.HFILTER.TYPED" || h.optionalCommands[45] != "ARROW.SEGMENT.PROJECT" || h.optionalCommands[46] != "ARROW.SEGMENT.SET.V3" || h.optionalCommands[47] != arrowInsertLimitsCommand {
				t.Fatal("probe inventory moved")
			}
		}
	}
}

func TestArrowModuleSourceProjectionCapability(t *testing.T) {
	for _, advertised := range []bool{false, true} {
		for _, limit := range []int{47, 48, 49} {
			c := newDirectRedisClient(nil, timeouts{})
			h := &arrowModuleCapabilityReplies{hashPresent: advertised, insertLimits: true, optionalLimit: limit}
			c.AddHook(h)
			if err := checkArrowModule(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if c.hashPresent != (advertised && limit == 49) || c.insertLimits != (limit >= 48) ||
				h.optionalCommands[48] != arrowSourceProjectionCommand {
				t.Fatalf("wrong source projection capabilities: advertised=%v, limit=%d", advertised, limit)
			}
		}
	}
}
