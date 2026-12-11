# Specification

## Scan transport

`adbc.redis.scan_transport` is a statement option. `native` uses the standard
driver path and is the default. `arrow` sends eligible HASH payload reads
directly over the authenticated RESP3 connection to the module. Engines other
than the Redis ADBC driver retain their original transports.

- Managed reads keep pinned snapshot visibility, selected physical keys,
  row-ID and tombstone checks. The module returns raw positional fields in
  `ARROW.HMGET` IPC pages. Null and empty binary values remain distinct.
- Live and unmanaged reads keep existing source selection and validation.
  `ARROW.HGETALL` returns a complete image per selected key. An absent HASH
  contributes no row. The command routes one application key at a time.
- Module commands preserve native HASH command ACLs. Malformed IPC and
  unavailable module commands fail affected scans. The driver splits a
  managed read only after a direct response-budget refusal. It preserves the
  statement pin across each resulting slice.

The independent RESP3 scan path is implemented here. Redis catalog,
snapshot, discovery, and write operations still use the existing go-redis
transport. A database-wide module mode independent of go-redis would need a
replacement transport for those operations and equivalent behavioral coverage.

## Measurement

Run the existing SF 0.1 suites on independent Redis Software hosts at
verified 4× QPF, and disable Redis aggregate pushdown for the module scan
measurements. Every accepted execution must record decoded Arrow pages and
pass the harness's independent result check. Store the actual module binary
digest alongside the driver patch digest. The first EC2 run used timed
diagnostics to verify page use. The statement metrics option lets later runs
collect byte counts and request/decode times without sampling or writing
diagnostics sidecars during timing.

See [intent](intent.md) and [implementation plan](plan.md).
