# Plan

2026-12-01 (base main `f6dc832b`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Tests first.** In `benchmarks/olap-release/test_flex_compaction.py`, extend `FakeClient`: `RETURN` pages can lose documents and shrink `total_results` to match, as on the restarted fixture, and row `HGET` is answered. Add tests for:
   - the immediate, named refusal on a content-loading loss;
   - the row-HASH point-term value and the recorded comparison;
   - probe failures that name their cause without document keys.

   Confirm they fail on main.
2. **Fix.** In `benchmarks/olap-release/flex_compaction.py`, add `point_term_value`, `content_loading` and `describe`. Use them in `gate()`'s exemption inspection, and refuse at once on a confirmed loss in `wait_until_compacted`.
3. **Docs.** Update the [harness README](../../../../benchmarks/olap-release/README.md#flex-index-compaction-gate) and the amended [exemption spec](../flex-ssb-compacted/spec.md#harness-gate).
4. **Verify.**
   - Run the harness unit suite as CI does.
   - Run the new gate against the local Software Flex fixture for both TPC-DS profiles (SF1 and SF 0.1), with healthy content loading after a fresh load.
   - Record what could not be reproduced live.
