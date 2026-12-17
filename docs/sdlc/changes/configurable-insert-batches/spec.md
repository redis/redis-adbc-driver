# Contract

The original 8192-row range below is superseded by the
[16,384-row compatibility contract](../arrow-16384-compatibility/spec.md).

See [intent](intent.md) and [plan](plan.md).

- Driver database/connection option `adbc.redis.arrow_insert_batch_rows` accepts
  auto or 1..8192. It applies to optional typed/packed source HASH writes. Auto
  preserves 128 in standard; fastest receives the measured safe winner.
- Module mutable numeric configuration `arrow.hash-insert-max-rows` accepts
  128..8192. A read-only, destination-key-routed `ARROW.HINSERT.LIMITS <key>`
  returns protocol version, configured row ceiling, byte and cell ceilings. Keep the
  1 MiB request budget, 128-field and 65,536-cell bounds. Oversized requests are rejected before
  decoding/mutation. Old modules or optional-command ACL refusals retain 128.
  Malformed capability replies, I/O errors and uncertain mutation replies stop;
  never replay acknowledged or uncertain rows. A concurrent admin reduction may
  reject a later chunk; report the acknowledged prefix and stop without replay.
- Preserve create-only guards, native ACL/OOM/propagation, exact Arrow values,
  null/empty distinctions, partial acknowledgments, cancellation, routing and
  existing supported-environment restrictions.
- Two fresh task-exclusive m7g.2xlarge hosts, Redis Software RAM only with active
  verified 4× QPF, six Search workers, mnp32, one primary/no replica, 4-GiB DB,
  noeviction, TLS and AOF always. Use make -C go redis-up and verify native fsync.
  Follow private naming/ownership policy and creation-tag instances/roots/ENIs.
- Sweep requested row ceilings 128/256/512/1024/2048/4096/8192 for 10,000-row
  typed live appends at 3 and 105 fields. All public fields indexed before timing;
  one discarded warmup and seven shuffled measured repetitions per cell, on
  each host. Retain exact validation, command counts and source/library hashes.
- Observe a separate same-shard canary GET client at 200 Hz during ExecuteUpdate.
  Report complete latency samples, p99/max, throughput and bounded memory/OOM
  evidence. A candidate default must validate on both hosts/shapes, have no OOM,
  preserve the byte ceiling, and keep per-cell aggregate probe p99 <=100 ms and
  maximum <=250 ms. Among admissible candidates choose the smallest geometric-
  mean elapsed time across hosts/shapes; report tradeoffs and remaining noise.
  Live appends retain the existing 4,096-row validation/conversion window;
  4,096/8,192 row ceilings therefore select the same implementation here. Treat
  this as one class and prefer its smaller ceiling for the automatic default.
  If all larger candidates fail these bounds, keep auto at 128 and expose the
  explicit option. Check the actual automatic final binary/module after tuning.
- Publish driver evidence and internal module source manifests separately; keep
  internal source, policy/owner values, licenses, credentials, AWS IDs and raw
  operational logs private. Delete owned instances/roots/ENIs and record cost.
