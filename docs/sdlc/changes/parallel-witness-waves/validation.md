# TPC-H Q4 on dedicated EC2

The SF 0.1 A/B used the canonical Arrow projection, the same loaded Arm64 host and the same driver binary. Redis Software used four QPF workers, TLS, RESP3 and a driver worker budget of four. The driver source was `032c15ce8c72a127fdcd4febe09f191263781d91` and the module source was `bd1e273c8a63acb22813c2fbedf64805d9fc71f0`.

| Configuration | Redis median | PostgreSQL median |
| --- | ---: | ---: |
| Parallel waves disabled | 110.801 ms | |
| Parallel waves enabled | 105.992 ms | |
| PostgreSQL comparison | | 18.151 ms |

All four executions per toggle returned the same exact five rows with SHA-256 `c85044ad741aa94c966c6f5122571240954d419ad337113dfb7ced92d266f641`. The parallel receipt changed from zero to two on every execution. Both settings read 180 witness pages in six total waves and used nine overall wire batches. Witness request and reply sizes held at 167,638 and 45,273 bytes.

The 4.3% median difference on one query leaves a substantial gap. The experiment stays opt-in and outside the cumulative parity candidate.
