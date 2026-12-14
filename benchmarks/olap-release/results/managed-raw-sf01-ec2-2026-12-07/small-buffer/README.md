# Intermediate 1-MiB buffer control

Source `0448ced0047a2fd319384c08e3a59ea0efcf6a50` uses the streaming managed
raw decoder with a 1-MiB per-cursor retention limit. Only **SSB (13 queries)**
and **TPC-H (22)** ran in this condition, all SF 0.1, all four products,
one warm-up and three timed complete fetches. **560 outputs** validated
independently. TPC-DS was intentionally omitted from this intermediate control.

[Native timings](native/RESULTS.md), [paired changes](COMPARISON.md) and the
[selected-suite integrity audit](evidence-audit.json) preserve this coverage.
The audit includes 560 corresponding baseline outputs separately; those baseline
executions are already counted by the main study and must not be counted twice.
The repeated TPC-H Q1/Q9 [profile summaries](profiles/tpch) retain exact typed
result digests, row counts, source/test/query/binary hashes and all numeric metrics.
Baseline profile folders are copies of the original baseline measurements.

A normal 10,000-row wide reply can exceed this retention limit, repeatedly
allocating its frame buffer. The [main study](../README.md) describes the final
16-MiB policy and its separate complete three-suite run. Do not present this
intermediate control as the final decoder or as 134-query coverage.

```sh
python benchmarks/olap-release/audit_selected_suites.py \
  "$BASELINE_OUTPUT" "$SMALL_BUFFER_OUTPUT/native" \
  --control-revision 0448ced0047a2fd319384c08e3a59ea0efcf6a50 \
  --suites ssb tpch --output "$SMALL_BUFFER_OUTPUT/evidence-audit.json"
```
