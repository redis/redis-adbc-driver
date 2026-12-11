# Intent

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `f6de2204`.

Make the benchmark SQL planner consume Arrow row pages from the Apache Arrow
Redis module. Keep the native transport available for Redis Software databases
without the module. Apply the scan transport to managed, live, and unmanaged
HASH tables. Validate SSB, TPC-H, and TPC-DS on separate EC2 hosts and record
module use alongside the independent result validation.

See [specification](spec.md) and [implementation plan](plan.md).
