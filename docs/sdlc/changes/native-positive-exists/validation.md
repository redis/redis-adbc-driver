# TPC-H Q4 on dedicated EC2

The SF 0.1 A/B used one loaded Arm64 instance, canonical Arrow projections and the same binary. Redis Software ran in RAM with four QPF workers, TLS and RESP3. The measured driver source was `2c8601865306c8183850381962149a391f1b9714` with Arrow module `17c416d1f133e6e7db14955a08a7ccf2b39f448d`. Both new commands were advertised by the installed Redis Software package.

| Configuration | Median | Wire batches | Arrow row IPC bytes |
| --- | ---: | ---: | ---: |
| Native positive semijoin disabled | 106.552 ms | 9 | 785,200 |
| Native positive semijoin enabled | 59.872 ms | 7 | 0 |
| PostgreSQL | 17.585 ms | | |

All four executions per toggle returned the same exact five rows with SHA-256 `c85044ad741aa94c966c6f5122571240954d419ad337113dfb7ced92d266f641`. The native positive-semi-join counter was zero when disabled and one when enabled. The former projected witness read 180 pages and sent 167,638 bytes of requested keys. The native path uses compact membership partials and no outer HASH row IPC.

The focused Go framing and grouped EXISTS integration tests passed. The focused Rust tests passed for duplicate preserved keys, NULL values, overlap between probe waves, final group counts, and rejection of invalid masks and witness-side aggregates.
