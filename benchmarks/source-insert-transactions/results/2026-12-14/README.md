# Native source insert transactions — 2026-12-14

Live-table ADBC `ExecuteUpdate` on a bound 10,000-row Arrow batch. Seven measured trials per cell after one excluded warmup; each invocation also inserts one untimed row to warm the execution pool. Rows and every public field validated independently outside timing. All public fields have Search indexes before loading. Times include driver conversion, registration checks, transfer and acknowledgment; they exclude setup, binding, input generation and full validation. Search catch-up is not an additional timing boundary in this driver API measurement.

| Persistence | Fields | Keys | Parent median (s) | Candidate median (s) | Change |
|---|---:|---|---:|---:|---:|
| AOF every write | 3 | Shared tag | 0.9436 | 0.5157 | -45.3% |
| AOF every write | 3 | Untagged | 0.9394 | 0.9427 | +0.4% |
| AOF every write | 105 | Shared tag | 9.5797 | 4.3936 | -54.1% |
| AOF every write | 105 | Untagged | 9.5698 | 9.5199 | -0.5% |
| Disabled | 3 | Shared tag | 0.2419 | 0.2587 | +6.9% |
| Disabled | 105 | Shared tag | 3.3989 | 3.7433 | +10.1% |

Lower time is better. This is one native client and one fixture, not saturated capacity or a claim of statistical significance. Three fields comprise two BIGINTs and one VARCHAR; 105 fields comprise 49 BIGINTs and 56 VARCHARs. Integers exceed 2^53 and are checked exactly.

Parent and candidate use the identical frozen profile source. The parent is `3538ccb4`; the candidate applies only the archived production patch. One task-exclusive m7g.2xlarge host uses shared AWS hardware tenancy. Server CPUs 0–3 / 16 GiB; Linux client CPUs 4–7 / 4 GiB, through a Docker published loopback port with verified TLS. Redis Software RAM has one primary, no replica, noeviction, active verified 4× QPF and six Search workers. Each durability phase is checked through management and the physical primary. AOF every write is restored in a finally block.

The default fastest profile automatically enables transactions for native fallback batches with two or more keys sharing the same nonempty Redis hash tag, up to 128 rows and the existing 1-MiB request target. Standard retains ordinary pipelines. No additional opt-in, regrouping or reordering is required. Untagged/mixed-tag inputs retain plain pipelining; their measurements serve as an unchanged-path control. Packed Arrow commands and managed row functions already provide server execution batches and are unchanged.

MULTI/EXEC permissions are required for eligible batches. Runtime errors do not roll back successful commands. A lost reply stops without replay, and acknowledged counts are lower bounds. Native go-redis may pipeline MULTI with its commands, so a rejected MULTI can leave independently applied writes; the driver does not retry that input. Do not add shared tags without considering shard concentration.

The next source-backed module candidates are in [module development notes](../../module-next.md).

All 96 trials (84 measured, 12 warmups) are in [trials.json](trials.json). See [verification](verification.json), [resources](resources.json), [source manifest](source-manifest.json), and [cleanup](cleanup.json).
