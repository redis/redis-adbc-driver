# TPC-H Q11 on dedicated EC2

The SF 0.1 A/B used one loaded Arm64 instance running Redis Software RAM with four QPF workers, TLS and RESP3. Both phases added `ps_availqty` to the same partsupp Arrow projection. The measured driver source was `787570e2de878228d7dd2e20b0c5a9bf0a216689` and the Arrow module source was `5d5063ebba798d405153f0b26a7a9d6245d21468`.

| Configuration | Redis median | PostgreSQL median |
| --- | ---: | ---: |
| Subtotal reuse disabled, expanded projection | 51.360 ms | |
| Subtotal reuse enabled, expanded projection | 48.754 ms | |
| Primary benchmark replay | 48.020 ms | 15.732 ms |

All four executions per toggle returned the same exact 2,541 rows with result SHA-256 `7557b9eea04b8e6a1d1b03d7c37af7a4b93a4301e05c9ce46a8d3638d6195baa`. The subtotal-reuse counter changed from zero to one in every execution. The primary replay used one native Arrow table join and ten probe pages in two wire batches.

This PR preserves the repository's current benchmark projection settings. The measured code improvement compares only the two phases with the same expanded projection.
