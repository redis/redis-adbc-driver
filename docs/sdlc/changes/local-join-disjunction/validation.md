# TPC-H Q19 on dedicated EC2

The SF 0.1 control used the same loaded Arm64 instance, canonical Arrow projection and binary for both phases. Redis Software ran in RAM with four QPF workers, TLS and RESP3. The measured driver source was `a51c1bc682999308a04027515497581ecb61444a` and the Arrow module source was `93dd82ade9988ce5e08bdf7dcc4714b74e6d4756`.

| Configuration | Median | Arrow compute rows | Arrow IPC bytes | Wire batches |
| --- | ---: | ---: | ---: | ---: |
| Local disjunction disabled | 46.419 ms | 1,432 | 248,528 | 2 |
| Local disjunction enabled | 36.675 ms | 716 | 115,344 | 2 |
| PostgreSQL | 5.515 ms | | | |

The four executions per toggle produced the same exact scalar result with SHA-256 `8404957536724f95bdf22f25619459f6b3afff6c02f48cd6b8ff4bb00913a703`. The work counters matched within each phase.
