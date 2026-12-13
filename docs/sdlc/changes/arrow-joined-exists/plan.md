# Joined EXISTS verification

Check duplicate witnesses, NULL keys, missing join matches, and multiple EXISTS predicates joined by OR on Redis Software with active 4× QPF and the Arrow module. Compare full-fetch timings with `REDIS_ARROW_PROJECTED_JOINED_EXISTS` enabled and disabled on dedicated Arm64 EC2. Verify exact output and `managed_projected_joined_exists` activation for TPC-DS Q35 and related workload queries.

Focused Go checks passed on the main-based branch. Dedicated Software execution is pending. See the [intent](intent.md) and [contract](spec.md).
