# TPC-H Q8 on dedicated EC2

The SF 0.1 A/B used one loaded Arm64 instance, the same Arrow storage and an unchanged query. Redis Software ran in RAM with four QPF workers, TLS and RESP3. The measured driver source was `ef89b293d8c395d546363c5ea0d671503d4be3be` and the Arrow module source was `791603b1a5eb74742acaeb697abcc13cfabf9449`.

| Configuration | Redis median | PostgreSQL median |
| --- | ---: | ---: |
| Conditional share disabled, same host | 346.466 ms | |
| Conditional share enabled, same host | 32.465 ms | |
| Primary benchmark replay | 32.380 ms | 36.322 ms |

The four executions per toggle produced the same exact two rows with result SHA-256 `9c8287cf46beb736ee47bf5c320b44a9cc030bdac441815ad9666e6e7352a6a5`. The expanded native join counter was zero with the optimization disabled and one with it enabled on all four runs. The primary run decoded 26 rows and 5,008 Arrow IPC bytes.

`TestArrowProjectedConditionalShare` passed on the dedicated Redis Software fixture. It checks an all-NULL year, a zero numerator, exact Decimal sums, and fallback for a discontinuous dimension key range. This branch rebases the measured optimization onto current main and supplies the existing optional join arguments.
