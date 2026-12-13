# Joined EXISTS verification

Check duplicate witnesses, NULL keys, missing join matches, and multiple EXISTS predicates joined by OR on Redis Software with active 4× QPF and the Arrow module. Compare full-fetch timings with `REDIS_ARROW_PROJECTED_JOINED_EXISTS` enabled and disabled on dedicated Arm64 EC2. Verify exact output and `managed_projected_joined_exists` activation for TPC-DS Q35 and related workload queries.

Focused Go checks passed on the main-based branch. Dedicated Arm64 EC2 validated all executions for TPC-DS Q10, Q35, and Q69. The same-host medians fell from 306.842 ms to 111.181 ms, from 1,040.327 ms to 537.107 ms, and from 289.039 ms to 146.383 ms. Three native key sets ran in every enabled execution. The integrated full-suite run remains pending. See the [intent](intent.md) and [contract](spec.md).
