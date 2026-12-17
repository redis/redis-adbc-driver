// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

// OptionStringScanTransport selects the row payload transport for managed SQL reads.
const OptionStringScanTransport = "adbc.redis.scan_transport"

// OptionStringArrowScanMetrics reports completed data-plane work for the latest SELECT.
const OptionStringArrowScanMetrics = "adbc.redis.arrow_scan_metrics"

const (
	arrowHashScanRows         = 256
	arrowHashPipelinePages    = 8
	arrowHashScanFields       = 512
	arrowHashScanRequestBytes = 1 << 20
	arrowHashScanReplyBytes   = 8 << 20
)

type arrowHashScanKey struct{}
type arrowHashKindsKey struct{}

var errArrowTypedHashUnavailable = errors.New("typed Arrow HASH export unavailable")

// Set only by a managed scan whose requested projection is dense enough to
// benefit from one traversal. Sparse projections retain their existing API.
type arrowWideHashProjectionKey struct{}

type arrowHashScanMetricsKey struct{}

type arrowHashScanMetrics struct {
	typedFilterPages, segmentProjectPages, segmentProjectRows                                                  atomic.Int64
	wideHashRequests, segmentTopKPages, segmentTopKInputRows, segmentTopKCandidates                            atomic.Int64
	typedHashPages                                                                                             atomic.Int64
	segmentNativePositiveSizingSamples, segmentNativePositiveSizingRows, segmentNativePositiveSizingPlans      atomic.Int64
	preparedAggregateTuples, reusedAggregateGroupKeys                                                          atomic.Int64
	rollupInternedRows, rollupInternedMerges, rollupKeyFallbacks, rollupPreparedInputRows                      atomic.Int64
	rollupNativeInternedGroups                                                                                 atomic.Int64
	managedJoinBloomChecks, managedJoinBloomRejections, managedJoinBroadSemijoinRowsPruned                     atomic.Int64
	managedJoinBlockPagesSkipped, managedJoinBlockBlocksSkipped, managedJoinBlockRowsSkipped                   atomic.Int64
	managedJoinBlockMetadataBytes, managedJoinBlockMetadataBuilds                                              atomic.Int64
	exactDistinctPartials, exactDistinctValuesReceived, exactDistinctValuesRetained                            atomic.Int64
	managedJoinTypedGroupMemoHits, managedJoinNumericSlotReads                                                 atomic.Int64
	managedJoinRangeCostFilters, managedJoinOrCostFilters, managedJoinSetPairCostPairs                         atomic.Int64
	projectedDistinctAntiGroups                                                                                atomic.Int64
	compactProjectedDistinctAntiPlans                                                                          atomic.Int64
	compactDistinctAntiFinishPlans, compactDistinctAntiFinishRows, compactDistinctAntiOutputNanos              atomic.Int64
	streamedDistinctKeys                                                                                       atomic.Int64
	managedJoinMemoHits, managedJoinIndexPages, managedJoinIndexSkipped, managedJoinParallelBatches            atomic.Int64
	managedJoinDropAttempts, managedJoinDropReleased, managedJoinDropAbsent, managedJoinDropErrors             atomic.Int64
	managedJoinGroupMemoHits                                                                                   atomic.Int64
	managedFixedPartialGroupMemoHits                                                                           atomic.Int64
	managedJoinEarlyProbes                                                                                     atomic.Int64
	managedJoinSparseMembershipSkips                                                                           atomic.Int64
	managedJoinTextAnyPlans                                                                                    atomic.Int64
	managedSingletonCrossPlans                                                                                 atomic.Int64
	managedJoinAntiPlans                                                                                       atomic.Int64
	managedCompactAntiGroupPlans                                                                               atomic.Int64
	managedCompactTextJoinCountPlans, managedCompactTextJoinCountGroups                                        atomic.Int64
	compactItemHavingPlans, compactItemHavingPairs                                                             atomic.Int64
	nativeCompositeIntermediatePlans, nativeCompositeIntermediatePairs, nativeCompositeIntermediateRows        atomic.Int64
	managedJoinTextBuild, managedJoinTextProbe                                                                 atomic.Int64
	preaggregatedLeftJoin                                                                                      atomic.Int64
	orderedPrefixInputRows, orderedPrefixEvaluatedRows, orderedPrefixPartitions                                atomic.Int64
	managedLeftCountPages                                                                                      atomic.Int64
	projectedLeftHistogramKeys                                                                                 atomic.Int64
	projectedSnowflakeKeyPages, projectedSnowflakeKeyRows                                                      atomic.Int64
	preparedStarCompositeKeySkips                                                                              atomic.Int64
	outerLeafDemands, outerLeafFactRows, outerLeafCandidateRows                                                atomic.Int64
	preparedSnowflakeCapSkips, preparedSnowflakeCapHits                                                        atomic.Int64
	segmentSemiKeysetPages, segmentSemiKeysetBytes                                                             atomic.Int64
	segmentFilteredMembershipPages, segmentFilteredMembershipKeys                                              atomic.Int64
	segmentSemiHashFilteredRows                                                                                atomic.Int64
	segmentSemiReusedPages, segmentSemiPositionalPages                                                         atomic.Int64
	segmentSemiWitnessPruned, segmentSemiWitnessKeyBytes                                                       atomic.Int64
	segmentSemiWitnessWaves, segmentSemiWitnessStreamed, segmentSemiWitnessCursorHits                          atomic.Int64
	segmentSemiWitnessCompact                                                                                  atomic.Int64
	segmentSemiWitnessPages, segmentSemiWitnessBytes                                                           atomic.Int64
	segmentNativePositiveJoins                                                                                 atomic.Int64
	reusedGroupedJoin                                                                                          atomic.Int64
	managedWeightedJoinRows, managedWeightedProjectedJoinRows                                                  atomic.Int64
	managedPreaggregatedJoinRows                                                                               atomic.Int64
	managedMultiJoinPlans, managedMultiJoinAttempts                                                            atomic.Int64
	managedJoinedUnionFourSumArms, managedJoinedUnionWideGroupArms                                             atomic.Int64
	managedJoinedUnionArms                                                                                     atomic.Int64
	managedMixedWherePlans, managedMixedWhereGroups, managedMixedWhereLeaves                                   atomic.Int64
	managedMixedWherePrefixPlans                                                                               atomic.Int64
	managedLocalIntegerORPlans, managedLocalIntegerORGroups, managedExpandedJoinPlans                          atomic.Int64
	managedThirdKeyNativeEqualityPlans                                                                         atomic.Int64
	sharedCTERankNeighborPlans, sharedCTERankNeighborInputRows, sharedCTERankNeighborOutputRows                atomic.Int64
	managedThirdKeyJoinPlans, managedThirdKeyJoinTuples, managedThirdKeyJoinMatchedRows                        atomic.Int64
	managedIntegerRangeGroupPlans                                                                              atomic.Int64
	managedOuterFactFixedSums                                                                                  atomic.Int64
	weightedAverageRollupPlans, weightedAverageRollupKeys, weightedAverageRollupGroups                         atomic.Int64
	managedCandidateKeyCountJoins, managedCandidateKeyCountKeys                                                atomic.Int64
	managedIdenticalRankMemberships                                                                            atomic.Int64
	managedNonNullPrefixRollups, managedNonNullPrefixRollupExcludedGroups                                      atomic.Int64
	managedRepeatedPrefixRollups, managedRepeatedPrefixRollupGroups                                            atomic.Int64
	managedRepeatedPrefixFactProbePlans                                                                        atomic.Int64
	managedJoinExpressionPlans, managedJoinColumnComparisons, managedJoinConditionalSums                       atomic.Int64
	segmentWitnessOuterGroups, segmentWitnessOuterRows                                                         atomic.Int64
	compactWitnessCountRows                                                                                    atomic.Int64
	nativeWitnessJoinPlans, nativeWitnessJoinPages, nativeWitnessJoinPartialGroups                             atomic.Int64
	nativeWitnessJoinPrunedRows, nativeWitnessJoinStateBytes                                                   atomic.Int64
	nativeWitnessJoinBuildNanos, nativeWitnessJoinDenseCells                                                   atomic.Int64
	managedTableJoinBuildBitmapPlans, managedTableJoinBuildBitmapKeys, managedTableJoinBuildBitmapBytes        atomic.Int64
	managedV4JoinPlans, managedDerivedJoinPlans, deferredUnionTwoDimensionOrders                               atomic.Int64
	managedV10JoinPlans, managedJoinDateSets                                                                   atomic.Int64
	managedWindowJoinPlans, managedWindowJoinGroups                                                            atomic.Int64
	managedTableJoinPlans, managedTableJoinBuildPages, managedTableJoinProbePages, managedTableJoinPrunedPages atomic.Int64
	managedJoinPredicatePrunedPages                                                                            atomic.Int64
	managedTableJoinBuildPrunedPages                                                                           atomic.Int64
	managedTableJoinPipelines                                                                                  atomic.Int64
	managedTableJoinDeepPipelines, managedTableJoinProbeRequests                                               atomic.Int64
	managedSegmentParallelBatches, costReoriented, costIndexPreferred                                          atomic.Int64
	segmentPrefixAggregatePages, segmentPrefixAggregateRows, segmentPrefixAntiAggregatePages                   atomic.Int64
	segmentPrefixAggregateWaves                                                                                atomic.Int64
	segmentPrefixKeyPlans, segmentPrefixKeyPages, segmentPrefixKeyRows                                         atomic.Int64
	segmentPrefixKeyMatches, segmentPrefixKeyReplyBytes                                                        atomic.Int64
	managedCohortPages, columnarJoinRows, columnarJoinProbeRows, columnarTypedJoinKeyLookups                   atomic.Int64
	managedDecimalCohortScans, managedDecimalCohortPages, managedDecimalCohortLanes                            atomic.Int64
	managedNativeGroupMembershipPlans, managedNativeGroupMembershipRHSPages                                    atomic.Int64
	managedNativeGroupMembershipKeys, managedNativeGroupMembershipPrunedRows                                   atomic.Int64
	managedGroupedMembershipPlans, managedGroupedMembershipGroupsRead, managedGroupedMembershipGroupsKept      atomic.Int64
	snowflakeDateSidewaysDemands, snowflakeCrossKeyLookups, snowflakeCrossKeyBuildRows                         atomic.Int64
	managedStarPlans, managedStarJoinPlans, managedStarPages, managedStarReturnedGroups                        atomic.Int64
	managedCTEFusedBuilds, managedCTEFusedHits                                                                 atomic.Int64
	managedCTESetBranches, managedCTEAvgBranches, managedCTEGroupedBranches                                    atomic.Int64
	nativeUnionAverageBranches                                                                                 atomic.Int64
	compactJoinedSetArms                                                                                       atomic.Int64
	compactFullJoinTypedPlans, compactFullJoinTypedRows                                                        atomic.Int64
	compactFullJoinSetRows, compactFullJoinSetHits                                                             atomic.Int64
	compactFullJoinHashProbes                                                                                  atomic.Int64
	managedUnionJoinBranches                                                                                   atomic.Int64
	managedSegmentPages, managedSegmentSkipped, managedSegmentFactReductions                                   atomic.Int64
	starRangeDemands, starRangeIndexScans, snowflakeRangeDemands, snowflakePrunedJoinSelections                atomic.Int64
	parallelSnowflakeCandidateChunks                                                                           atomic.Int64
	windowOrderReusePartitions, windowRadixSortPartitions, windowIntegerPartitionRows                          atomic.Int64
	fixedWidthTripleMaterializedJoinPlans                                                                      atomic.Int64
	fixedWidthMaterializedJoinRows, denseJoinBuildRows, disjointJoinInputs                                     atomic.Int64
	fixedWidthFullJoinRows                                                                                     atomic.Int64
	orderedPrefixFullJoinRows                                                                                  atomic.Int64
	orderedPrefixArmSumRows                                                                                    atomic.Int64
	windowPrefixAggregateRows, windowCompactSumRows, windowSharedFrameRows                                     atomic.Int64
	windowFixedWidthSortPartitions, windowPeerLayoutSkippedRows                                                atomic.Int64
	windowPartitionDecimalAverageRows, windowPartitionDecimalAverageResults                                    atomic.Int64
	windowRunningExtremaRows                                                                                   atomic.Int64
	segmentRangeCountPages, segmentRangeCountRows, segmentRangeCountRetainedRows, segmentRangeCountReplyBytes  atomic.Int64
	segmentRangeCountProbes, segmentRangeCountInputs, segmentLeftPairCountProbes                               atomic.Int64
	snowflakeDimensionBounds                                                                                   atomic.Int64
	segmentRangeRetainedGroups                                                                                 atomic.Int64
	typedAggregateResiduals                                                                                    atomic.Int64
	projectedExistsDemandBindings                                                                              atomic.Int64
	projectedJoinedExists                                                                                      atomic.Int64
	disjointGroupBranches                                                                                      atomic.Int64
	groupedSumPivots                                                                                           atomic.Int64
	earlyEmptyJoins                                                                                            atomic.Int64
	joinedScalarAverageRows, joinedScalarAverageKeys                                                           atomic.Int64
	joinedScalarMinimumRows, joinedScalarMinimumKeys                                                           atomic.Int64
	boundedRankInputs, boundedRankRows                                                                         atomic.Int64
	materializedMaxJoinKeys                                                                                    atomic.Int64
	boundedJoinSearchCostProbes, boundedJoinSearchCostCountsSkipped                                            atomic.Int64
	emptyFactKeyIntersections                                                                                  atomic.Int64
	shardCandidateWindows, shardCandidateBytes, shardCandidateSearchSync, shardCandidateSearchAsync            atomic.Int64
	shardCursorPages, shardCursorRows, shardCursorSearchPages, shardCursorAggregatePages                       atomic.Int64
	guardedLivePoints, atomicPointReads                                                                        atomic.Int64
	projectedPages, fullPages, rows, ipcBytes                                                                  atomic.Int64
	requestNanos, decodeNanos, wireBatches                                                                     atomic.Int64
	snapshotCandidateWindowReads, smallJoinCompleteReads, smallJoinCompleteHits                                atomic.Int64
	columnarPages, computePages, computeInputs, computeRows                                                    atomic.Int64
	computeProjectionPages, computeFilterPages, computeReductionPages, computeJoinPages                        atomic.Int64
	computeFixedPages, computeGroupedPages, computeHashFilterPages, computeSemiJoinPages                       atomic.Int64
	scalarCohortScans, scalarCohortMembers, cteUnionScans                                                      atomic.Int64
	loweredDateMemberships                                                                                     atomic.Int64
	reusedGroupedDerived                                                                                       atomic.Int64
	compactSharedDecimalPlans, compactSharedDecimalGroups                                                      atomic.Int64
	nativeTypedSumMergePlans, nativeTypedSumMergeGroups                                                        atomic.Int64
	nativeTypedSumFinishPlans, nativeTypedSumFinishRows                                                        atomic.Int64
	nativeTypedSumReductionsShared                                                                             atomic.Int64
	nativeGroupedDecimalAnchorLookups, nativeGroupedDecimalAnchorSpillBuckets                                  atomic.Int64
	nativeGroupedDecimalAnchorFallbacks                                                                        atomic.Int64
	nativeGroupedDecimalSumPlans, nativeGroupedDecimalSumPartials, nativeGroupedDecimalSumGroups               atomic.Int64
	nativeGroupedDecimalTopKPlans, nativeGroupedDecimalTopKInputs, nativeGroupedDecimalTopKRows                atomic.Int64
	nativeGroupReceiveNanos, nativeGroupMergeNanos                                                             atomic.Int64
	nativeGroupSubtotalNanos, nativeGroupHavingNanos, nativeGroupOutputNanos                                   atomic.Int64
	reusedGroupedHavingSubtotal                                                                                atomic.Int64
	cteDerivedUnionDistinctPushes                                                                              atomic.Int64
	sharedUnionDistincts                                                                                       atomic.Int64
	projectedUnionOperandArms, projectedUnionOperandTuples                                                     atomic.Int64
	computeDirectoryNanos, computeMergeNanos, computeBulkPages, computeDirectoryScans                          atomic.Int64
	managedStarJoinPrunedPages, computeBitmapPages                                                             atomic.Int64
	compactFixedWindowBatches, compactFixedWindowRows, compactFixedWindowWideSums                              atomic.Int64
	cohortSourceNanos, cohortEvalNanos                                                                         atomic.Int64
	positionalDecimalRatioPlans, positionalDecimalRatioAccepted                                                atomic.Int64
	positionalDecimalRatioRejected, positionalDecimalRatioFallbacks                                            atomic.Int64
	positionalDecimalTopKPlans, positionalDecimalTopKInputRows, positionalDecimalTopKRetainedRows              atomic.Int64
	positionalFullJoinRows, positionalSelectRows                                                               atomic.Int64

	filteredTailCountPlans, filteredTailCountPartials, filteredTailCountGroups atomic.Int64
}

func (m *arrowHashScanMetrics) json() string {
	if m == nil {
		return "{}"
	}
	b, _ := json.Marshal(map[string]int64{
		"wide_hash_requests":                   m.wideHashRequests.Load(),
		"segment_topk_pages":                   m.segmentTopKPages.Load(),
		"segment_topk_input_rows":              m.segmentTopKInputRows.Load(),
		"segment_topk_candidates":              m.segmentTopKCandidates.Load(),
		"compact_fixed_window_batches":         m.compactFixedWindowBatches.Load(),
		"compact_fixed_window_rows":            m.compactFixedWindowRows.Load(),
		"compact_fixed_window_wide_sums":       m.compactFixedWindowWideSums.Load(),
		"ordered_prefix_input_rows":            m.orderedPrefixInputRows.Load(),
		"ordered_prefix_evaluated_rows":        m.orderedPrefixEvaluatedRows.Load(),
		"ordered_prefix_partitions":            m.orderedPrefixPartitions.Load(),
		"managed_weighted_join_rows":           m.managedWeightedJoinRows.Load(),
		"managed_weighted_projected_join_rows": m.managedWeightedProjectedJoinRows.Load(),
		"managed_preaggregated_join_rows":      m.managedPreaggregatedJoinRows.Load(),
		"preaggregated_left_join":              m.preaggregatedLeftJoin.Load(),
		"managed_left_count_pages":             m.managedLeftCountPages.Load(),
		"projected_left_histogram_keys":        m.projectedLeftHistogramKeys.Load(),
		"projected_snowflake_key_pages":        m.projectedSnowflakeKeyPages.Load(),
		"projected_snowflake_key_rows":         m.projectedSnowflakeKeyRows.Load(),
		"projected_distinct_anti_groups":       m.projectedDistinctAntiGroups.Load(),
		"streamed_distinct_keys":               m.streamedDistinctKeys.Load(),
		"segment_semijoin_keyset_pages":        m.segmentSemiKeysetPages.Load(),
		"segment_filtered_membership_pages":    m.segmentFilteredMembershipPages.Load(),
		"segment_filtered_membership_keys":     m.segmentFilteredMembershipKeys.Load(),
		"segment_semijoin_keyset_bytes":        m.segmentSemiKeysetBytes.Load(),
		"segment_semijoin_hash_filtered_rows":  m.segmentSemiHashFilteredRows.Load(),
		"segment_semijoin_reused_pages":        m.segmentSemiReusedPages.Load(),
		"segment_semijoin_positional_pages":    m.segmentSemiPositionalPages.Load(),
		"segment_semijoin_witness_pages":       m.segmentSemiWitnessPages.Load(),
		"segment_semijoin_witness_bytes":       m.segmentSemiWitnessBytes.Load(),
		"segment_native_positive_join_plans":   m.segmentNativePositiveJoins.Load(),

		"segment_native_positive_sizing_samples": m.segmentNativePositiveSizingSamples.Load(),
		"segment_native_positive_sizing_rows":    m.segmentNativePositiveSizingRows.Load(),
		"segment_native_positive_sizing_plans":   m.segmentNativePositiveSizingPlans.Load(),

		"compact_projected_distinct_anti_plans": m.compactProjectedDistinctAntiPlans.Load(),
		"compact_distinct_anti_finish_plans":    m.compactDistinctAntiFinishPlans.Load(),
		"compact_distinct_anti_finish_rows":     m.compactDistinctAntiFinishRows.Load(),
		"compact_distinct_anti_output_ns":       m.compactDistinctAntiOutputNanos.Load(),

		"segment_semijoin_witness_pages_pruned":      m.segmentSemiWitnessPruned.Load(),
		"segment_semijoin_witness_request_key_bytes": m.segmentSemiWitnessKeyBytes.Load(),
		"segment_semijoin_witness_waves":             m.segmentSemiWitnessWaves.Load(),
		"segment_semijoin_witness_streamed_replies":  m.segmentSemiWitnessStreamed.Load(),
		"segment_semijoin_witness_cursor_hits":       m.segmentSemiWitnessCursorHits.Load(),
		"segment_semijoin_witness_compact_replies":   m.segmentSemiWitnessCompact.Load(),

		"prepared_aggregate_tuples":               m.preparedAggregateTuples.Load(),
		"reused_aggregate_group_keys":             m.reusedAggregateGroupKeys.Load(),
		"rollup_interned_rows":                    m.rollupInternedRows.Load(),
		"rollup_native_interned_groups":           m.rollupNativeInternedGroups.Load(),
		"rollup_interned_merges":                  m.rollupInternedMerges.Load(),
		"rollup_key_fallbacks":                    m.rollupKeyFallbacks.Load(),
		"rollup_prepared_input_rows":              m.rollupPreparedInputRows.Load(),
		"managed_join_bloom_checks":               m.managedJoinBloomChecks.Load(),
		"managed_join_bloom_rejections":           m.managedJoinBloomRejections.Load(),
		"managed_join_broad_semijoin_rows_pruned": m.managedJoinBroadSemijoinRowsPruned.Load(),
		"managed_join_block_pages_skipped":        m.managedJoinBlockPagesSkipped.Load(),
		"managed_join_block_blocks_skipped":       m.managedJoinBlockBlocksSkipped.Load(),
		"managed_join_block_rows_skipped":         m.managedJoinBlockRowsSkipped.Load(),
		"managed_join_block_metadata_bytes":       m.managedJoinBlockMetadataBytes.Load(),
		"managed_join_block_metadata_builds":      m.managedJoinBlockMetadataBuilds.Load(),
		"exact_distinct_partials":                 m.exactDistinctPartials.Load(),
		"exact_distinct_values_received":          m.exactDistinctValuesReceived.Load(),
		"exact_distinct_values_retained":          m.exactDistinctValuesRetained.Load(),

		"managed_local_integer_or_plans":  m.managedLocalIntegerORPlans.Load(),
		"managed_local_integer_or_groups": m.managedLocalIntegerORGroups.Load(),
		"managed_join_drop_attempts":      m.managedJoinDropAttempts.Load(),
		"managed_join_drop_released":      m.managedJoinDropReleased.Load(),
		"managed_join_drop_absent":        m.managedJoinDropAbsent.Load(),
		"managed_join_drop_errors":        m.managedJoinDropErrors.Load(),

		"shared_cte_rank_neighbor_plans":       m.sharedCTERankNeighborPlans.Load(),
		"shared_cte_rank_neighbor_input_rows":  m.sharedCTERankNeighborInputRows.Load(),
		"shared_cte_rank_neighbor_output_rows": m.sharedCTERankNeighborOutputRows.Load(),
		"managed_mixed_where_plans":            m.managedMixedWherePlans.Load(),
		"managed_mixed_where_groups":           m.managedMixedWhereGroups.Load(),
		"managed_mixed_where_leaves":           m.managedMixedWhereLeaves.Load(),
		"managed_mixed_where_prefix_plans":     m.managedMixedWherePrefixPlans.Load(),

		"managed_identical_rank_memberships":            m.managedIdenticalRankMemberships.Load(),
		"managed_nonnull_prefix_rollups":                m.managedNonNullPrefixRollups.Load(),
		"managed_nonnull_prefix_rollup_excluded_groups": m.managedNonNullPrefixRollupExcludedGroups.Load(),
		"managed_third_key_native_equality_plans":       m.managedThirdKeyNativeEqualityPlans.Load(),
		"managed_third_key_join_plans":                  m.managedThirdKeyJoinPlans.Load(),
		"managed_third_key_join_tuples":                 m.managedThirdKeyJoinTuples.Load(),
		"managed_third_key_join_matched_rows":           m.managedThirdKeyJoinMatchedRows.Load(),
		"managed_repeated_prefix_rollups":               m.managedRepeatedPrefixRollups.Load(),
		"managed_repeated_prefix_rollup_groups":         m.managedRepeatedPrefixRollupGroups.Load(),
		"managed_repeated_prefix_fact_probe_plans":      m.managedRepeatedPrefixFactProbePlans.Load(),

		"reused_grouped_join":                  m.reusedGroupedJoin.Load(),
		"managed_multi_join_attempts":          m.managedMultiJoinAttempts.Load(),
		"managed_union_join_reduced_branches":  m.managedUnionJoinBranches.Load(),
		"managed_joined_union_four_sum_arms":   m.managedJoinedUnionFourSumArms.Load(),
		"managed_joined_union_wide_group_arms": m.managedJoinedUnionWideGroupArms.Load(),
		"managed_joined_union_arms":            m.managedJoinedUnionArms.Load(),
		"managed_join_range_cost_filters":      m.managedJoinRangeCostFilters.Load(),
		"managed_join_or_cost_filters":         m.managedJoinOrCostFilters.Load(),
		"managed_join_set_pair_cost_pairs":     m.managedJoinSetPairCostPairs.Load(),
		"managed_multi_join_plans":             m.managedMultiJoinPlans.Load(),
		"managed_expanded_join_plans":          m.managedExpandedJoinPlans.Load(),
		"managed_integer_range_group_plans":    m.managedIntegerRangeGroupPlans.Load(),
		"managed_outer_fact_fixed_sums":        m.managedOuterFactFixedSums.Load(),
		"weighted_average_rollup_plans":        m.weightedAverageRollupPlans.Load(),
		"weighted_average_rollup_keys":         m.weightedAverageRollupKeys.Load(),
		"weighted_average_rollup_groups":       m.weightedAverageRollupGroups.Load(),
		"managed_candidate_key_count_joins":    m.managedCandidateKeyCountJoins.Load(),
		"managed_candidate_key_count_keys":     m.managedCandidateKeyCountKeys.Load(),
		"managed_join_predicate_pruned_pages":  m.managedJoinPredicatePrunedPages.Load(),
		"managed_join_expression_plans":        m.managedJoinExpressionPlans.Load(),
		"managed_join_column_comparisons":      m.managedJoinColumnComparisons.Load(),
		"segment_witness_outer_groups":         m.segmentWitnessOuterGroups.Load(),
		"compact_witness_count_rows":           m.compactWitnessCountRows.Load(),
		"native_witness_join_plans":            m.nativeWitnessJoinPlans.Load(),
		"native_witness_join_pages":            m.nativeWitnessJoinPages.Load(),
		"native_witness_join_partial_groups":   m.nativeWitnessJoinPartialGroups.Load(),
		"native_witness_join_pruned_rows":      m.nativeWitnessJoinPrunedRows.Load(),
		"native_witness_join_state_bytes":      m.nativeWitnessJoinStateBytes.Load(),
		"native_witness_join_build_ns":         m.nativeWitnessJoinBuildNanos.Load(),
		"native_witness_join_dense_cells":      m.nativeWitnessJoinDenseCells.Load(),
		"segment_witness_outer_rows":           m.segmentWitnessOuterRows.Load(),
		"managed_join_conditional_sums":        m.managedJoinConditionalSums.Load(),
		"managed_v4_join_plans":                m.managedV4JoinPlans.Load(),
		"deferred_union_two_dimension_orders":  m.deferredUnionTwoDimensionOrders.Load(),
		"managed_v10_join_plans":               m.managedV10JoinPlans.Load(),
		"managed_join_date_sets":               m.managedJoinDateSets.Load(),
		"managed_derived_join_plans":           m.managedDerivedJoinPlans.Load(),
		"managed_window_join_plans":            m.managedWindowJoinPlans.Load(),
		"managed_window_join_groups":           m.managedWindowJoinGroups.Load(),
		"managed_join_memo_hits":               m.managedJoinMemoHits.Load(),
		"managed_join_typed_group_memo_hits":   m.managedJoinTypedGroupMemoHits.Load(),
		"managed_join_numeric_slot_reads":      m.managedJoinNumericSlotReads.Load(),
		"fixed_partial_group_memo_hits":        m.managedFixedPartialGroupMemoHits.Load(),
		"managed_join_group_memo_hits":         m.managedJoinGroupMemoHits.Load(),
		"managed_join_early_probes":            m.managedJoinEarlyProbes.Load(),
		"managed_join_sparse_membership_skips": m.managedJoinSparseMembershipSkips.Load(),
		"managed_join_text_any_plans":          m.managedJoinTextAnyPlans.Load(),
		"managed_singleton_cross_plans":        m.managedSingletonCrossPlans.Load(),
		"managed_join_anti_plans":              m.managedJoinAntiPlans.Load(),
		"managed_compact_anti_group_plans":     m.managedCompactAntiGroupPlans.Load(),

		"managed_table_join_build_bitmap_plans": m.managedTableJoinBuildBitmapPlans.Load(),
		"managed_table_join_build_bitmap_keys":  m.managedTableJoinBuildBitmapKeys.Load(),
		"managed_table_join_build_bitmap_bytes": m.managedTableJoinBuildBitmapBytes.Load(),

		"managed_compact_text_join_count_plans":  m.managedCompactTextJoinCountPlans.Load(),
		"managed_compact_text_join_count_groups": m.managedCompactTextJoinCountGroups.Load(),

		"managed_native_group_membership_plans":       m.managedNativeGroupMembershipPlans.Load(),
		"managed_native_group_membership_rhs_pages":   m.managedNativeGroupMembershipRHSPages.Load(),
		"managed_native_group_membership_keys":        m.managedNativeGroupMembershipKeys.Load(),
		"managed_native_group_membership_pruned_rows": m.managedNativeGroupMembershipPrunedRows.Load(),

		"compact_item_having_plans":            m.compactItemHavingPlans.Load(),
		"compact_item_having_pairs":            m.compactItemHavingPairs.Load(),
		"native_composite_intermediate_plans":  m.nativeCompositeIntermediatePlans.Load(),
		"native_composite_intermediate_pairs":  m.nativeCompositeIntermediatePairs.Load(),
		"native_composite_intermediate_rows":   m.nativeCompositeIntermediateRows.Load(),
		"managed_join_index_pages":             m.managedJoinIndexPages.Load(),
		"managed_join_index_skipped":           m.managedJoinIndexSkipped.Load(),
		"managed_join_parallel_batches":        m.managedJoinParallelBatches.Load(),
		"managed_join_text_build_dictionaries": m.managedJoinTextBuild.Load(),
		"managed_join_text_probe_dictionaries": m.managedJoinTextProbe.Load(),
		"managed_star_plans":                   m.managedStarPlans.Load(),
		"managed_star_join_plans":              m.managedStarJoinPlans.Load(),
		"managed_cohort_pages":                 m.managedCohortPages.Load(),
		"managed_decimal_cohort_scans":         m.managedDecimalCohortScans.Load(),
		"managed_decimal_cohort_pages":         m.managedDecimalCohortPages.Load(),
		"managed_decimal_cohort_lanes":         m.managedDecimalCohortLanes.Load(),
		"managed_grouped_membership_plans":     m.managedGroupedMembershipPlans.Load(),
		"managed_grouped_membership_read":      m.managedGroupedMembershipGroupsRead.Load(),
		"managed_grouped_membership_kept":      m.managedGroupedMembershipGroupsKept.Load(),
		"segment_prefix_aggregate_pages":       m.segmentPrefixAggregatePages.Load(),
		"segment_prefix_aggregate_waves":       m.segmentPrefixAggregateWaves.Load(),
		"segment_prefix_anti_aggregate_pages":  m.segmentPrefixAntiAggregatePages.Load(),
		"segment_prefix_aggregate_rows":        m.segmentPrefixAggregateRows.Load(),
		"columnar_typed_join_key_lookups":      m.columnarTypedJoinKeyLookups.Load(),
		"snowflake_cross_key_build_rows":       m.snowflakeCrossKeyBuildRows.Load(),
		"snowflake_cross_key_lookups":          m.snowflakeCrossKeyLookups.Load(),
		"snowflake_date_sideways_demands":      m.snowflakeDateSidewaysDemands.Load(),
		"columnar_join_probe_rows":             m.columnarJoinProbeRows.Load(),
		"columnar_join_input_rows":             m.columnarJoinRows.Load(),
		"managed_star_pages":                   m.managedStarPages.Load(),
		"managed_segment_parallel_batches":     m.managedSegmentParallelBatches.Load(),
		"cost_reoriented":                      m.costReoriented.Load(),
		"cost_index_preferred":                 m.costIndexPreferred.Load(),
		"managed_star_returned_groups":         m.managedStarReturnedGroups.Load(),
		"managed_cte_set_branches":             m.managedCTESetBranches.Load(),
		"compact_joined_set_arms":              m.compactJoinedSetArms.Load(),
		"compact_full_join_typed_plans":        m.compactFullJoinTypedPlans.Load(),
		"compact_full_join_typed_rows":         m.compactFullJoinTypedRows.Load(),
		"compact_full_join_set_rows":           m.compactFullJoinSetRows.Load(),
		"compact_full_join_set_hits":           m.compactFullJoinSetHits.Load(),
		"compact_full_join_hash_probes":        m.compactFullJoinHashProbes.Load(),
		"managed_cte_avg_branches":             m.managedCTEAvgBranches.Load(),
		"native_union_average_branches":        m.nativeUnionAverageBranches.Load(),
		"managed_cte_grouped_branches":         m.managedCTEGroupedBranches.Load(),
		"managed_cte_fused_builds":             m.managedCTEFusedBuilds.Load(),
		"managed_cte_fused_hits":               m.managedCTEFusedHits.Load(),
		"managed_segment_fact_reductions":      m.managedSegmentFactReductions.Load(),
		"managed_segment_pages":                m.managedSegmentPages.Load(),
		"managed_segment_skipped":              m.managedSegmentSkipped.Load(),
		"parallel_snowflake_candidate_chunks":  m.parallelSnowflakeCandidateChunks.Load(),
		"star_range_index_scans":               m.starRangeIndexScans.Load(),
		"streamed_join_empty_fact_keys":        m.emptyFactKeyIntersections.Load(),
		"snowflake_range_demands":              m.snowflakeRangeDemands.Load(),
		"segment_left_pair_count_probes":       m.segmentLeftPairCountProbes.Load(),
		"segment_range_retained_groups":        m.segmentRangeRetainedGroups.Load(),
		"segment_range_count_pages":            m.segmentRangeCountPages.Load(),
		"segment_range_count_inputs":           m.segmentRangeCountInputs.Load(),
		"segment_range_count_probes":           m.segmentRangeCountProbes.Load(),
		"segment_range_count_rows":             m.segmentRangeCountRows.Load(),
		"segment_range_count_retained_rows":    m.segmentRangeCountRetainedRows.Load(),
		"segment_range_count_reply_bytes":      m.segmentRangeCountReplyBytes.Load(),
		"snowflake_dimension_bounds":           m.snowflakeDimensionBounds.Load(),
		"snowflake_pruned_join_selections":     m.snowflakePrunedJoinSelections.Load(),
		"window_order_reuse_partitions":        m.windowOrderReusePartitions.Load(),
		"window_radix_sort_partitions":         m.windowRadixSortPartitions.Load(),
		"window_integer_partition_rows":        m.windowIntegerPartitionRows.Load(),
		"window_running_extrema_rows":          m.windowRunningExtremaRows.Load(),
		"window_prefix_aggregate_rows":         m.windowPrefixAggregateRows.Load(),
		"window_compact_sum_rows":              m.windowCompactSumRows.Load(),
		"window_shared_frame_rows":             m.windowSharedFrameRows.Load(),
		"window_fixed_width_sort_partitions":   m.windowFixedWidthSortPartitions.Load(),
		"window_peer_layout_skipped_rows":      m.windowPeerLayoutSkippedRows.Load(),
		"fixed_width_full_join_rows":           m.fixedWidthFullJoinRows.Load(),
		"ordered_prefix_full_join_rows":        m.orderedPrefixFullJoinRows.Load(),
		"ordered_prefix_arm_sum_rows":          m.orderedPrefixArmSumRows.Load(),
		"fixed_width_materialized_join_rows":   m.fixedWidthMaterializedJoinRows.Load(),
		"dense_join_build_rows":                m.denseJoinBuildRows.Load(),
		"disjoint_join_inputs":                 m.disjointJoinInputs.Load(),
		"prepared_star_composite_skips":        m.preparedStarCompositeKeySkips.Load(),
		"prepared_snowflake_cap_skips":         m.preparedSnowflakeCapSkips.Load(),
		"outer_leaf_demands":                   m.outerLeafDemands.Load(),
		"outer_leaf_fact_rows":                 m.outerLeafFactRows.Load(),
		"outer_leaf_candidate_rows":            m.outerLeafCandidateRows.Load(),
		"prepared_snowflake_cap_hits":          m.preparedSnowflakeCapHits.Load(),
		"typed_aggregate_residuals":            m.typedAggregateResiduals.Load(),
		"projected_exists_demand_bindings":     m.projectedExistsDemandBindings.Load(),
		"managed_projected_joined_exists":      m.projectedJoinedExists.Load(),
		"managed_disjoint_group_branches":      m.disjointGroupBranches.Load(),
		"grouped_sum_pivots":                   m.groupedSumPivots.Load(),
		"early_empty_joins":                    m.earlyEmptyJoins.Load(),
		"joined_scalar_average_rows":           m.joinedScalarAverageRows.Load(),
		"joined_scalar_average_keys":           m.joinedScalarAverageKeys.Load(),
		"joined_scalar_minimum_rows":           m.joinedScalarMinimumRows.Load(),
		"joined_scalar_minimum_keys":           m.joinedScalarMinimumKeys.Load(),
		"bounded_rank_inputs":                  m.boundedRankInputs.Load(),
		"bounded_rank_rows":                    m.boundedRankRows.Load(),
		"materialized_max_join_keys":           m.materializedMaxJoinKeys.Load(),
		"star_range_demands":                   m.starRangeDemands.Load(),
		"atomic_point_reads":                   m.atomicPointReads.Load(),
		"guarded_live_points":                  m.guardedLivePoints.Load(),
		"hmget_pages":                          m.projectedPages.Load(), "hgetall_pages": m.fullPages.Load(),
		"shard_candidate_windows": m.shardCandidateWindows.Load(), "shard_candidate_bytes": m.shardCandidateBytes.Load(),
		"shard_candidate_search_sync": m.shardCandidateSearchSync.Load(), "shard_candidate_search_async": m.shardCandidateSearchAsync.Load(),
		"shard_cursor_pages": m.shardCursorPages.Load(), "shard_cursor_rows": m.shardCursorRows.Load(),
		"shard_cursor_search_pages": m.shardCursorSearchPages.Load(), "shard_cursor_aggregate_pages": m.shardCursorAggregatePages.Load(),

		"window_partition_decimal_average_rows":    m.windowPartitionDecimalAverageRows.Load(),
		"window_partition_decimal_average_results": m.windowPartitionDecimalAverageResults.Load(),

		"bounded_join_search_cost_probes":         m.boundedJoinSearchCostProbes.Load(),
		"bounded_join_search_cost_counts_skipped": m.boundedJoinSearchCostCountsSkipped.Load(),

		"rows": m.rows.Load(), "ipc_bytes": m.ipcBytes.Load(),
		"request_ns": m.requestNanos.Load(), "decode_ns": m.decodeNanos.Load(),
		"typed_filter_pages": m.typedFilterPages.Load(), "segment_project_pages": m.segmentProjectPages.Load(), "segment_project_rows": m.segmentProjectRows.Load(),
		"wire_batches": m.wireBatches.Load(), "typed_hash_pages": m.typedHashPages.Load(),
		"columnar_pages":                      m.columnarPages.Load(),
		"snapshot_candidate_window_reads":     m.snapshotCandidateWindowReads.Load(),
		"small_join_complete_candidate_reads": m.smallJoinCompleteReads.Load(),
		"small_join_complete_candidate_hits":  m.smallJoinCompleteHits.Load(),
		"compute_pages":                       m.computePages.Load(), "compute_input_rows": m.computeInputs.Load(), "compute_rows": m.computeRows.Load(),
		"compute_projection_pages": m.computeProjectionPages.Load(), "compute_filter_pages": m.computeFilterPages.Load(),
		"compute_reduction_pages": m.computeReductionPages.Load(), "compute_join_pages": m.computeJoinPages.Load(),
		"scalar_cohort_scans": m.scalarCohortScans.Load(), "scalar_cohort_members": m.scalarCohortMembers.Load(),
		"compact_shared_decimal_plans":       m.compactSharedDecimalPlans.Load(),
		"compact_shared_decimal_groups":      m.compactSharedDecimalGroups.Load(),
		"lowered_date_memberships":           m.loweredDateMemberships.Load(),
		"reused_grouped_derived":             m.reusedGroupedDerived.Load(),
		"native_typed_sum_merge_plans":       m.nativeTypedSumMergePlans.Load(),
		"native_typed_sum_finish_plans":      m.nativeTypedSumFinishPlans.Load(),
		"native_typed_sum_finish_rows":       m.nativeTypedSumFinishRows.Load(),
		"native_typed_sum_reductions_shared": m.nativeTypedSumReductionsShared.Load(),
		"native_typed_sum_merge_groups":      m.nativeTypedSumMergeGroups.Load(),
		"native_group_receive_ns":            m.nativeGroupReceiveNanos.Load(),
		"native_group_merge_ns":              m.nativeGroupMergeNanos.Load(),
		"native_group_subtotal_ns":           m.nativeGroupSubtotalNanos.Load(),
		"native_group_having_ns":             m.nativeGroupHavingNanos.Load(),
		"native_group_output_ns":             m.nativeGroupOutputNanos.Load(),
		"reused_grouped_having_subtotal":     m.reusedGroupedHavingSubtotal.Load(),
		"cte_union_pushes":                   m.cteUnionScans.Load(),
		"cte_derived_union_distinct_pushes":  m.cteDerivedUnionDistinctPushes.Load(),
		"shared_union_distincts":             m.sharedUnionDistincts.Load(),
		"projected_union_operand_arms":       m.projectedUnionOperandArms.Load(),
		"projected_union_operand_tuples":     m.projectedUnionOperandTuples.Load(),
		"compute_directory_ns":               m.computeDirectoryNanos.Load(), "compute_merge_ns": m.computeMergeNanos.Load(),
		"compute_bulk_pages": m.computeBulkPages.Load(), "compute_directory_scans": m.computeDirectoryScans.Load(),
		"cohort_source_ns": m.cohortSourceNanos.Load(), "cohort_eval_ns": m.cohortEvalNanos.Load(),
		"compute_hashfilter_pages": m.computeHashFilterPages.Load(),
		"compute_semijoin_pages":   m.computeSemiJoinPages.Load(),
		"compute_fixed_pages":      m.computeFixedPages.Load(), "compute_grouped_pages": m.computeGroupedPages.Load(),

		"native_grouped_decimal_sum_plans":            m.nativeGroupedDecimalSumPlans.Load(),
		"native_grouped_decimal_sum_partials":         m.nativeGroupedDecimalSumPartials.Load(),
		"native_grouped_decimal_sum_groups":           m.nativeGroupedDecimalSumGroups.Load(),
		"native_grouped_decimal_topk_plans":           m.nativeGroupedDecimalTopKPlans.Load(),
		"native_grouped_decimal_topk_inputs":          m.nativeGroupedDecimalTopKInputs.Load(),
		"native_grouped_decimal_topk_rows":            m.nativeGroupedDecimalTopKRows.Load(),
		"native_grouped_decimal_anchor_lookups":       m.nativeGroupedDecimalAnchorLookups.Load(),
		"native_grouped_decimal_anchor_spill_buckets": m.nativeGroupedDecimalAnchorSpillBuckets.Load(),
		"native_grouped_decimal_anchor_fallbacks":     m.nativeGroupedDecimalAnchorFallbacks.Load(),

		"managed_table_join_pipelines": m.managedTableJoinPipelines.Load(),

		"managed_table_join_deep_pipelines": m.managedTableJoinDeepPipelines.Load(),
		"managed_table_join_probe_requests": m.managedTableJoinProbeRequests.Load(),

		"managed_table_join_plans":              m.managedTableJoinPlans.Load(),
		"managed_table_join_build_pages":        m.managedTableJoinBuildPages.Load(),
		"managed_table_join_probe_pages":        m.managedTableJoinProbePages.Load(),
		"managed_table_join_pruned_pages":       m.managedTableJoinPrunedPages.Load(),
		"managed_table_join_build_pruned_pages": m.managedTableJoinBuildPrunedPages.Load(),
		"managed_star_join_pruned_pages":        m.managedStarJoinPrunedPages.Load(),
		"compute_bitmap_pages":                  m.computeBitmapPages.Load(),
		"filtered_tail_count_plans":             m.filteredTailCountPlans.Load(),
		"filtered_tail_count_partials":          m.filteredTailCountPartials.Load(),
		"filtered_tail_count_groups":            m.filteredTailCountGroups.Load(),

		"segment_prefix_key_plans":       m.segmentPrefixKeyPlans.Load(),
		"segment_prefix_key_pages":       m.segmentPrefixKeyPages.Load(),
		"segment_prefix_key_rows":        m.segmentPrefixKeyRows.Load(),
		"segment_prefix_key_matches":     m.segmentPrefixKeyMatches.Load(),
		"segment_prefix_key_reply_bytes": m.segmentPrefixKeyReplyBytes.Load(),
		"positional_full_join_rows":      m.positionalFullJoinRows.Load(),
		"positional_select_rows":         m.positionalSelectRows.Load(),

		"positional_decimal_ratio_plans":     m.positionalDecimalRatioPlans.Load(),
		"positional_decimal_ratio_accepted":  m.positionalDecimalRatioAccepted.Load(),
		"positional_decimal_ratio_rejected":  m.positionalDecimalRatioRejected.Load(),
		"positional_decimal_ratio_fallbacks": m.positionalDecimalRatioFallbacks.Load(),

		"positional_decimal_topk_plans":         m.positionalDecimalTopKPlans.Load(),
		"positional_decimal_topk_input_rows":    m.positionalDecimalTopKInputRows.Load(),
		"positional_decimal_topk_retained_rows": m.positionalDecimalTopKRetainedRows.Load(),

		"fixed_width_triple_materialized_join_plans": m.fixedWidthTripleMaterializedJoinPlans.Load(),
	})
	return string(b)
}

func (s *store) arrowHashConnection(ctx context.Context, keys []string) *connectionImpl {
	conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl)
	if conn == nil {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != s || scope.pin == nil || scope.write || scope.maintenance {
		return nil
	}
	for _, key := range keys {
		if key != "" && snapshotRowPrefix(key) == "" {
			return nil
		}
	}
	return conn
}

// fetchArrowHashValues adapts the columnar reply for SQL operators still using
// row-oriented inputs. Simple snapshot projections can consume it directly.
func (c *connectionImpl) fetchArrowHashValues(ctx context.Context, keys, fields []string) ([][]any, error) {
	out := make([][]any, len(keys))
	err := c.fetchArrowHashPages(ctx, keys, fields, func(record arrow.RecordBatch, positions []int) error {
		materializeArrowHashRows(record, positions, out)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func packArrowHashFields(fields []string) (string, error) {
	if len(fields) == 0 || len(fields) > arrowHashScanFields {
		return "", errorf(adbc.StatusInvalidArgument, "ARROW.HMGET requires 1 to %d fields", arrowHashScanFields)
	}
	var packed []byte
	for _, field := range fields {
		if len(field) > 65535 || len(packed)+2+len(field) >= arrowHashScanRequestBytes {
			return "", errorf(adbc.StatusInvalidArgument, "ARROW.HMGET field list exceeds its request budget")
		}
		packed = binary.BigEndian.AppendUint16(packed, uint16(len(field)))
		packed = append(packed, field...)
	}
	return string(packed), nil
}

type arrowHashRequest struct {
	args      []string
	positions []int
	// A native error on this request invalidates the remainder of the batch.
	discardAfterServerError bool
	// A later request may get a fresh socket read timeout, still capped by the statement.
	renewReadDeadline bool
}

func projectedArrowHashRequest(packed string, keys []string, positions []int) arrowHashRequest {
	args := make([]string, 2, len(positions)+2)
	args[0], args[1] = "ARROW.HMGET", packed
	for _, i := range positions {
		args = append(args, keys[i])
	}
	return arrowHashRequest{args: args, positions: positions}
}

func (c *connectionImpl) fetchArrowHashPages(ctx context.Context, keys, fields []string, consume func(arrow.RecordBatch, []int) error) error {
	packed, err := packArrowHashFields(fields)
	if err != nil {
		return err
	}
	requestBytes, maxRows := arrowHashScanRequestBytes, 1024
	if c.clientCfg != nil && c.clientCfg.arrowInfo != nil {
		limits := c.clientCfg.arrowInfo.Limits
		requestBytes = min(requestBytes, limits.RequestBytes)
		maxRows = min(maxRows, limits.HashRows)
	}
	overhead := len(packed)
	if kinds, _ := ctx.Value(arrowHashKindsKey{}).([]byte); kinds != nil {
		fits := overhead+len(kinds) < requestBytes
		for _, key := range keys {
			if overhead+len(kinds)+len(key) > requestBytes {
				fits = false
				break
			}
		}
		if fits {
			overhead += len(kinds)
		} else {
			ctx = context.WithValue(ctx, arrowHashKindsKey{}, []byte(nil))
		}
	}
	pageRows := min(arrowHashScanRows, maxRows)
	if kinds, _ := ctx.Value(arrowHashKindsKey{}).([]byte); kinds != nil {
		pageRows = maxRows
	}
	requests := make([]arrowHashRequest, 0, arrowHashPipelinePages)
	batchBytes := 0
	for start := 0; start < len(keys); {
		end, size := start, overhead
		positions := make([]int, 0, min(pageRows, len(keys)-start))
		for end < len(keys) && len(positions) < pageRows && size+len(keys[end]) <= requestBytes {
			if keys[end] != "" {
				size += len(keys[end])
				positions = append(positions, end)
			}
			end++
		}
		if start == end {
			return errorf(adbc.StatusInvalidArgument, "ARROW.HMGET key exceeds its request budget")
		}
		if len(positions) != 0 {
			if len(requests) == cap(requests) || len(requests) > 0 && batchBytes+size > requestBytes {
				if err := c.consumeArrowHashRequests(ctx, packed, keys, fields, requests, consume); err != nil {
					return err
				}
				clear(requests)
				requests, batchBytes = requests[:0], 0
			}
			request := projectedArrowHashRequest(packed, keys, positions)
			if direct, ok := c.store.client.(*directRedisClient); ok && direct.hashWide && !direct.wideReadUnavailable.Load() && !c.store.standardArrowProfile && len(fields) > 12 && ctx.Value(arrowWideHashProjectionKey{}) != nil && ctx.Value(arrowHashKindsKey{}) == nil {
				request.args[0] = arrowWideHashCommand
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.wideHashRequests.Add(1)
				}
			}
			requests = append(requests, request)
			batchBytes += size
		}
		start = end
	}
	return c.consumeArrowHashRequests(ctx, packed, keys, fields, requests, consume)
}

func (c *connectionImpl) consumeArrowHashRequests(ctx context.Context, packed string, keys, fields []string, requests []arrowHashRequest, consume func(arrow.RecordBatch, []int) error) error {
	records := make([]arrow.RecordBatch, len(requests))
	defer func() {
		for _, record := range records {
			if record != nil {
				record.Release()
			}
		}
	}()
	kinds, _ := ctx.Value(arrowHashKindsKey{}).([]byte)
	wireRequests := requests
	if kinds != nil {
		if len(kinds) != len(fields) {
			return errorf(adbc.StatusInternal, "invalid typed HASH field bindings")
		}
		wireRequests = append([]arrowHashRequest(nil), requests...)
		for i, req := range requests {
			wireRequests[i].args = append([]string{"ARROW.HMGET.TYPED", packed, string(kinds)}, req.args[2:]...)
		}
	}
	replies, err := c.requestArrowHashBatch(ctx, wireRequests, func(i int, payload io.Reader) error {
		var err error
		records[i], err = readArrowHashSelectionTypes(payload, keys, requests[i].positions, len(fields), nil, kinds)
		return err
	})
	if err != nil {
		return arrowHashReadError(ctx, "ARROW.HMGET", err)
	}
	for i, reply := range replies {
		positions := requests[i].positions
		if reply.err != nil {
			if kinds != nil {
				if native, ok := reply.err.(arrowSearchServerError); ok && (strings.HasPrefix(native.Error(), "NOPERM ") || strings.HasPrefix(native.Error(), "ERR unknown command")) {
					return errArrowTypedHashUnavailable
				}
			}
			if kinds == nil && requests[i].args[0] == arrowWideHashCommand && wideHashCommandRefused(reply.err) {
				if direct, ok := c.store.client.(*directRedisClient); ok {
					direct.wideReadUnavailable.Store(true)
				}
				fallback := projectedArrowHashRequest(packed, keys, positions)
				if err := c.consumeArrowHashRequests(ctx, packed, keys, fields, []arrowHashRequest{fallback}, consume); err != nil {
					return err
				}
				continue
			}
			if arrowHashReplyBudgetRefusal(reply.err) && len(positions) > 1 {
				// The socket has already been drained. Split only the command
				// that Redis explicitly refused and preserve input row order.
				mid := len(positions) / 2
				halves := []arrowHashRequest{
					projectedArrowHashRequest(packed, keys, positions[:mid]),
					projectedArrowHashRequest(packed, keys, positions[mid:]),
				}
				if err := c.consumeArrowHashRequests(ctx, packed, keys, fields, halves, consume); err != nil {
					return err
				}
				continue
			}
			if c.flex && len(positions) == 1 && arrowHashReplyBudgetRefusal(reply.err) {
				if err := c.consumeFlexNativeHashRow(ctx, keys[positions[0]], fields, positions, consume); err != nil {
					return err
				}
				continue
			}
			return arrowHashReadError(ctx, "ARROW.HMGET", reply.err)
		}
		recordArrowHashMetrics(ctx, true, len(positions), reply.bytes, reply.decode)
		if kinds != nil {
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.typedHashPages.Add(1)
			}
		}
		if err := consume(records[i], positions); err != nil {
			return err
		}
		records[i].Release()
		records[i] = nil
	}
	return cancelled(ctx)
}

type arrowHashReply struct {
	bytes  int
	decode time.Duration
	err    error // a complete Redis error reply, which does not desynchronize RESP
}

func (c *connectionImpl) requestArrowHashBatch(ctx context.Context, requests []arrowHashRequest, decode func(int, io.Reader) error) ([]arrowHashReply, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	start := time.Now()
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	var decodeTime time.Duration
	if metrics != nil {
		defer func() { metrics.requestNanos.Add(int64(time.Since(start) - decodeTime)) }()
	}
	wire, err := c.leaseArrowSearch(ctx)
	if err != nil {
		return nil, err
	}
	reusable := false
	defer func() { c.arrowSearchPool.release(wire, reusable) }()
	commands := make([][]string, len(requests))
	for i, req := range requests {
		commands[i] = req.args
	}
	readDeadline, err := wire.sendDirectWithReadDeadline(ctx, commands)
	if err != nil {
		return nil, err
	}
	if metrics != nil {
		metrics.wireBatches.Add(1)
	}
	replies := make([]arrowHashReply, len(requests))
	var serverError error
	for i, req := range requests {
		if req.renewReadDeadline && wire.timeouts.read > 0 {
			nextDeadline := directDeadline(ctx, wire.timeouts.read)
			if !nextDeadline.Equal(readDeadline) {
				if err := wire.SetReadDeadline(nextDeadline); err != nil {
					if serverError != nil {
						return nil, serverError
					}
					return nil, err
				}
				readDeadline = nextDeadline
			}
		}
		size, err := wire.readArrowHashFrame(req.args[0], func(input io.Reader) error {
			started := time.Now()
			if serverError != nil {
				// Drain the remaining RESP frames without decoding or merging
				// rows that cannot contribute to the result.
				_, err := io.Copy(io.Discard, input)
				return err
			}
			err := decode(i, input)
			replies[i].decode = time.Since(started)
			decodeTime += replies[i].decode
			return err
		})
		if err != nil {
			if _, complete := err.(arrowSearchServerError); !complete {
				if serverError != nil {
					return nil, serverError
				}
				return nil, err
			}
			if req.discardAfterServerError && serverError == nil {
				serverError = err
			}
		}
		replies[i].bytes, replies[i].err = size, err
	}
	reusable = true
	if serverError != nil {
		return nil, serverError
	}
	return replies, nil
}

func arrowHashReadError(ctx context.Context, command string, err error) error {
	if ctxErr := cancelled(ctx); ctxErr != nil {
		return ctxErr
	}
	if native, ok := err.(arrowSearchServerError); ok {
		switch {
		case strings.HasPrefix(native.Error(), "ERR unknown command"):
			return errorf(adbc.StatusNotImplemented, "Arrow scan transport requires the Apache Arrow Redis module with %s", command)
		case strings.HasPrefix(native.Error(), "NOPERM "):
			return errorf(adbc.StatusUnauthorized, "%s: %v", command, native)
		}
	}
	var status adbc.Error
	if errors.As(err, &status) {
		return status
	}
	return errorf(adbc.StatusIO, "%s failed: %v", command, err)
}

func recordArrowHashMetrics(ctx context.Context, projected bool, rows, size int, elapsed time.Duration) {
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		if projected {
			metrics.projectedPages.Add(1)
		} else {
			metrics.fullPages.Add(1)
		}
		metrics.rows.Add(int64(rows))
		metrics.ipcBytes.Add(int64(size))
		metrics.decodeNanos.Add(int64(elapsed))
	}
	if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil {
		d.arrowHashPages.Add(1)
		d.arrowHashRows.Add(int64(rows))
	}
}

func decodeArrowHashPage(payload []byte, keys []string, positions []int, fields int, out [][]any) error {
	record, err := readArrowHashPage(payload, keys, positions, fields)
	if err != nil {
		return err
	}
	defer record.Release()
	materializeArrowHashRows(record, positions, out)
	return nil
}

func readArrowHashPage(payload []byte, keys []string, positions []int, fields int) (arrow.RecordBatch, error) {
	return readArrowHashPageFrom(bytes.NewReader(payload), keys, positions, fields)
}

func readArrowHashPageFrom(payload io.Reader, keys []string, positions []int, fields int) (arrow.RecordBatch, error) {
	return readArrowHashSelection(payload, keys, positions, fields, nil)
}

func readArrowHashSelection(payload io.Reader, keys []string, positions []int, fields int, selected *[]int) (arrow.RecordBatch, error) {
	return readArrowHashSelectionTypes(payload, keys, positions, fields, selected, nil)
}

func readArrowHashSelectionTypes(payload io.Reader, keys []string, positions []int, fields int, selected *[]int, kinds []byte) (arrow.RecordBatch, error) {
	invalid := func() (arrow.RecordBatch, error) {
		return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.HMGET IPC page")
	}
	if fields < 1 {
		return invalid()
	}
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return invalid()
	}
	defer reader.Release()
	schema := reader.Schema()
	count := fields + 1
	if kinds != nil {
		if len(kinds) != fields || kinds[0] != 0 {
			return invalid()
		}
		for _, kind := range kinds {
			if kind > 1 {
				return invalid()
			}
			count += int(kind)
		}
	}
	if schema.NumFields() != count || schema.Field(0).Name != "__key" || schema.Field(0).Nullable || !arrow.TypeEqual(schema.Field(0).Type, arrow.BinaryTypes.Binary) {
		return invalid()
	}
	numericPositions := []int{}
	for logical, physical := 0, 1; logical < fields; logical, physical = logical+1, physical+1 {
		f := schema.Field(physical)
		binary := arrow.TypeEqual(f.Type, arrow.BinaryTypes.Binary)
		compactNull := kinds != nil && kinds[logical] == 1 && arrow.TypeEqual(f.Type, arrow.Null)
		if f.Name != strconv.Itoa(logical) || !f.Nullable || !binary && !compactNull {
			return invalid()
		}
		if kinds != nil && kinds[logical] == 1 {
			numericPositions = append(numericPositions, physical)
			physical++
			f = schema.Field(physical)
			if f.Name != strconv.Itoa(logical)+".int64" || !f.Nullable || !arrow.TypeEqual(f.Type, arrow.PrimitiveTypes.Int64) {
				return invalid()
			}
		}
	}
	if !reader.Next() || reader.RecordBatch().NumRows() > int64(len(positions)) ||
		selected == nil && reader.RecordBatch().NumRows() != int64(len(positions)) {
		return invalid()
	}
	record := reader.RecordBatch()
	for _, pos := range numericPositions {
		raw, _ := record.Column(pos).(*array.Binary)
		numeric := record.Column(pos + 1).(*array.Int64)
		for row := range int(record.NumRows()) {
			if raw != nil && !raw.IsNull(row) && !numeric.IsNull(row) {
				return invalid()
			}
		}
	}
	keyColumn := record.Column(0).(*array.Binary)
	remaining := positions
	for row := range keyColumn.Len() {
		if keyColumn.IsNull(row) {
			return invalid()
		}
		key := string(keyColumn.Value(row))
		if selected != nil {
			for len(remaining) != 0 && keys[remaining[0]] != key {
				remaining = remaining[1:]
			}
		}
		if len(remaining) == 0 || keys[remaining[0]] != key {
			return invalid()
		}
		if selected != nil {
			*selected = append(*selected, remaining[0])
		}
		remaining = remaining[1:]
	}
	record.Retain()
	if reader.Next() || reader.Err() != nil || !wire.complete() {
		record.Release()
		return invalid()
	}
	return record, nil
}

func materializeArrowHashRows(record arrow.RecordBatch, positions []int, out [][]any) {
	columns := make([]*array.Binary, int(record.NumCols())-1)
	for i := range columns {
		columns[i] = record.Column(i + 1).(*array.Binary)
	}
	for row, pos := range positions {
		values := make([]any, len(columns))
		for i, column := range columns {
			if !column.IsNull(row) {
				values[i] = string(column.Value(row))
			}
		}
		out[pos] = values
	}
}

func arrowHashReplyBudgetRefusal(err error) bool {
	native, ok := err.(arrowSearchServerError)
	return ok && native.Error() == "ERR Arrow HASH read exceeds reply budget"
}

// Flex accepts rows larger than the module's IPC budget. A directly refused
// single-row page can use native HMGET under the same snapshot pin, then pass
// the row through the original visibility and projection checks.
func (c *connectionImpl) consumeFlexNativeHashRow(ctx context.Context, key string, fields []string, positions []int, consume func(arrow.RecordBatch, []int) error) error {
	values, err := c.store.redis(ctx).HMGet(ctx, key, fields...).Result()
	if err != nil {
		return wrapRedis(err, "failed to read Flex HASH row")
	}
	if len(values) != len(fields) {
		return errorf(adbc.StatusInvalidData, "invalid Flex HMGET reply length")
	}
	schema := make([]arrow.Field, len(fields)+1)
	schema[0] = arrow.Field{Name: keyField, Type: arrow.BinaryTypes.Binary}
	for i, field := range fields {
		schema[i+1] = arrow.Field{Name: field, Type: arrow.BinaryTypes.Binary, Nullable: true}
	}
	b := array.NewRecordBuilder(c.Alloc, arrow.NewSchema(schema, nil))
	defer b.Release()
	b.Field(0).(*array.BinaryBuilder).AppendString(key)
	for i, value := range values {
		column := b.Field(i + 1).(*array.BinaryBuilder)
		switch v := value.(type) {
		case string:
			column.AppendString(v)
		case nil:
			column.AppendNull()
		default:
			return errorf(adbc.StatusInvalidData, "invalid Flex HMGET field")
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	return consume(rec, positions)
}

// Each command retains the atomic whole-HASH image and uses one key so
// Redis Software can route unrelated live keys independently.
func (c *connectionImpl) readFullArrowHashes(ctx context.Context, keys []string, external bool) ([]aggRow, error) {
	out := make([]aggRow, len(keys))
	for start := 0; start < len(keys); {
		end, size := start, 0
		requests := make([]arrowHashRequest, 0, min(len(keys)-start, arrowHashPipelinePages))
		for end < len(keys) && len(requests) < cap(requests) && (end == start || size+len(keys[end]) <= arrowHashScanRequestBytes) {
			key := keys[end]
			requests = append(requests, arrowHashRequest{args: []string{"ARROW.HGETALL", key}})
			size += len(key)
			end++
		}
		replies, err := c.requestArrowHashBatch(ctx, requests, func(offset int, payload io.Reader) error {
			row, err := decodeFullArrowHash(payload)
			if row != nil && external {
				row[keyField] = keys[start+offset]
			}
			out[start+offset] = row
			return err
		})
		if err != nil {
			return nil, arrowHashReadError(ctx, "ARROW.HGETALL", err)
		}
		for offset, reply := range replies {
			if reply.err != nil {
				if external && strings.HasPrefix(reply.err.Error(), "WRONGTYPE ") {
					continue
				}
				if c.flex && arrowHashReplyBudgetRefusal(reply.err) {
					key := keys[start+offset]
					values, err := c.store.redis(ctx).HGetAll(ctx, key).Result()
					if external && unmanagedProjectionWrongType(err) {
						continue
					}
					if err != nil {
						return nil, wrapRedis(err, "failed to read Flex HASH image")
					}
					if len(values) != 0 {
						if external {
							values[keyField] = key
						}
						out[start+offset] = aggRow(values)
					}
					continue
				}
				return nil, arrowHashReadError(ctx, "ARROW.HGETALL", reply.err)
			}
			rows := 0
			if out[start+offset] != nil {
				rows = 1
			}
			recordArrowHashMetrics(ctx, false, rows, reply.bytes, reply.decode)
		}
		start = end
	}
	return out, cancelled(ctx)
}

func decodeFullArrowHash(payload io.Reader) (aggRow, error) {
	invalid := func() error { return errorf(adbc.StatusInvalidData, "invalid ARROW.HGETALL IPC page") }
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return nil, invalid()
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != 2 ||
		schema.Field(0).Name != "field" || schema.Field(1).Name != "value" {
		return nil, invalid()
	}
	for _, field := range schema.Fields() {
		if field.Nullable || !arrow.TypeEqual(field.Type, arrow.BinaryTypes.Binary) {
			return nil, invalid()
		}
	}
	if !reader.Next() {
		return nil, invalid()
	}
	record := reader.RecordBatch()
	fields, values := record.Column(0).(*array.Binary), record.Column(1).(*array.Binary)
	var row aggRow
	if fields.Len() > 0 {
		row = make(aggRow, fields.Len())
	}
	for i := range fields.Len() {
		if fields.IsNull(i) || values.IsNull(i) {
			return nil, invalid()
		}
		field := string(fields.Value(i))
		if _, repeated := row[field]; repeated {
			return nil, invalid()
		}
		row[field] = string(values.Value(i))
	}
	if reader.Next() || reader.Err() != nil || !wire.complete() {
		return nil, invalid()
	}
	return row, nil
}

// Hash pages contain exactly one complete IPC stream. Track the end marker
// while IPC reads its own body buffers directly from the bounded RESP frame.
type arrowHashIPCStream struct {
	io.Reader
	tail [8]byte
	size int
}

func (r *arrowHashIPCStream) Read(dst []byte) (int, error) {
	n, err := r.Reader.Read(dst)
	r.size += n
	if n >= len(r.tail) {
		copy(r.tail[:], dst[n-len(r.tail):n])
	} else if n != 0 {
		copy(r.tail[:], r.tail[n:])
		copy(r.tail[len(r.tail)-n:], dst[:n])
	}
	return n, err
}

func (r *arrowHashIPCStream) complete() bool {
	if r.size < len(r.tail) || r.size > arrowHashScanReplyBytes || r.tail != [8]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0} {
		return false
	}
	var remaining [1]byte
	_, err := io.ReadFull(r, remaining[:])
	return err == io.EOF
}

func readHashScanIPC(payload io.Reader) (*arrowHashIPCStream, *ipc.Reader, error) {
	wire := &arrowHashIPCStream{Reader: &io.LimitedReader{R: payload, N: arrowHashScanReplyBytes + 1}}
	reader, err := ipc.NewReader(wire, ipc.WithMetadataSizeLimit(arrowHashScanReplyBytes),
		ipc.WithBodySizeLimit(arrowHashScanReplyBytes))
	return wire, reader, err
}

func (w *arrowSearchWire) readArrowHashFrame(command string, decode func(io.Reader) error) (int, error) {
	kind, header, err := w.header()
	if err != nil {
		return 0, err
	}
	if kind != '$' {
		return 0, errArrowSearchRESP
	}
	size, err := respSize(header, arrowHashScanReplyBytes)
	if err != nil {
		return 0, errorf(adbc.StatusInvalidData, "%s result exceeds its byte budget or has an invalid length", command)
	}
	frame := &io.LimitedReader{R: w.reader, N: int64(size)}
	if err := decode(frame); err != nil {
		return 0, err
	}
	if frame.N != 0 {
		return 0, errArrowSearchRESP
	}
	var trailer [2]byte
	if _, err := io.ReadFull(w.reader, trailer[:]); err != nil {
		return 0, err
	}
	if trailer != [2]byte{'\r', '\n'} {
		return 0, errArrowSearchRESP
	}
	return size, nil
}

// Only a complete native command refusal permits the legacy read. The batch
// reader must have drained every reply; a transport/composed error stops above.
func wideHashCommandRefused(err error) bool {
	native, ok := err.(arrowSearchServerError)
	if !ok {
		return false
	}
	text := strings.ToLower(native.Error())
	return strings.HasPrefix(text, "err unknown command 'arrow.hmget.wide'") || strings.HasPrefix(text, "noperm ") && strings.HasSuffix(text, "'arrow.hmget.wide' command")
}
