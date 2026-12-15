# Contract

See [intent](intent.md) and [plan](plan.md).

- Pin clean pulled driver `05ba0ebcb2ce46d914dff59d658ded866a0ddf34` and module
  `91af36704b257a981a408c501f4b9647f63d3645`. Build the exact merged sources;
  never substitute an unmerged implementation or relabel the earlier experiment.
- Use two fresh task-exclusive m7g.2xlarge instances with policy-compliant tags
  at creation, encrypted roots and bounded termination fallbacks. Keep policy,
  ownership, infrastructure identifiers, credentials and internal module source
  outside public artifacts. Record compute rate and resource hours; delete all
  owned instances, volumes and primary interfaces after collection.
- Verify effective Software RAM mode, active 4× QPF, six Search workers, one
  primary/no replica, noeviction, 4-GiB database, TLS and native AOF-always policy.
  Server CPUs 0–3/16 GiB, timed client CPUs 4–7/4 GiB, no swap; no build workload
  during timing. Use identical inputs/indexes and ADBC timing boundaries.
- Repeat the nine synthetic workload shapes with seven measured repetitions and
  one discarded repetition per cell. Validate complete outputs and exact source
  field values outside timing. No ClickBench data or backup is involved.
- Run the merged pair on both hosts with same-host original-driver controls.
  Retain the original module/driver pair as a separate reference phase. Include
  current module/driver/library hashes, actual execution-path metrics, failures,
  environment/settings and all samples. Never replay an uncertain source write.
- Update README with final validated medians and measured tradeoffs. Keep earlier
  tables labeled by actual inputs, timing, revisions and server settings; do not
  mix the AOF-always matrix with historical persistence-disabled COPY timings.
