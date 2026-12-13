# TPC-H Q13 on dedicated EC2

The SF 0.1 control used the same loaded Arm64 instance, canonical Arrow projections and driver binary for both phases. Redis Software ran in RAM with four QPF workers, TLS and RESP3. The measured driver source was `2c018e4d17f8083500f0627d01cbebaf9dacbbac` and the Arrow module source was `bd1e273c8a63acb22813c2fbedf64805d9fc71f0`.

| Configuration | Redis median | PostgreSQL median |
| --- | ---: | ---: |
| Projected histogram disabled, same host | 158.845 ms | |
| Projected histogram enabled, same host | 29.421 ms | |
| Primary benchmark replay | 29.664 ms | 84.048 ms |

All four executions per toggle returned the same exact 37 rows with result SHA-256 `b97a4f4def01d9ccb9b9b03b4e002926b9ff446c47416603891764706aa9202e`. The histogram receipt went from zero to 15,000 preserved keys in each execution. The primary replay used four wire batches and 1,100,616 Arrow IPC bytes.

`TestProjectedCountHistogramSkipsUnrepresentedKeys` and `TestProjectedLeftCountHistogram` passed on the dedicated fixture. They check missing and right-only keys, zero counts, qualified column aliases, and exact fallback when the preserved customer key has duplicates or NULLs.
