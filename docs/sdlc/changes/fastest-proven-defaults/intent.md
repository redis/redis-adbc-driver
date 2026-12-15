# Complete the fastest-profile defaults audit

Date: 2026-12-15. Requestor: alberttwong. Status: implemented; human review pending.
Source: main `100bbd65`, following [PR #1159](https://github.com/redis/redis-adbc-driver/pull/1159)
and the test/documentation follow-up in [PR #1164](https://github.com/redis/redis-adbc-driver/pull/1164).

Applications selecting the default Arrow `fastest` profile should receive the
benchmark-proven driver optimizations without copying the benchmark harness's
environment switches. Audit all production optimization gates, distinguish
measured improvements from deliberately excluded experiments, and close the
remaining opt-in gaps. Do not retime historical results or infer module support
from a profile name.

See [contract](spec.md), [audit](audit.md), and [plan and evidence](plan.md).
