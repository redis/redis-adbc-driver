# Contract

The original 8192-row range below is superseded by the
[16,384-row compatibility contract](../arrow-16384-compatibility/spec.md).

See [intent](intent.md) and [plan](plan.md).

- Packed and typed source writes query `ARROW.LIMITS <first destination key>`
  through the same routed, non-retrying client context used for the write.
- Require version-1 JSON and validate hash-insert rows (128..8192), request bytes
  (1024..64 MiB) and array values (1..16,777,216). Accept additional JSON fields.
  Metadata is bounded to 64 KiB. Denied/unknown discovery, malformed metadata,
  cancellation and transport errors stop; do not guess older-module settings.
- Effective rows are the minimum of the existing user/profile preference,
  module row ceiling and floor(array values / transported field count). A budget
  unable to fit one row returns an explicit error. Encoded payload, destination
  keys and guard data must fit the request budget; split locally before sending.
- Refresh before every source batch, including within a 4096-row conversion
  slice and even for an explicit small row preference. Do not cache shard-local
  settings globally. A configuration change after discovery may still refuse a
  write; report the acknowledged prefix and stop without replay.
- Keep fastest auto at 4096, standard at 128 and the public explicit option at
  1..8192. Preserve preflight validation, guarded live registration, native
  collision/partial outcomes, ownership and Arrow buffer lifetimes. Do not change
  SQL or managed publication semantics or invent a new ingestion command.
- Validate on an isolated Redis Software fixture with verified active 4x QPF,
  RESP3, TLS, authenticated clients and the companion module revision. Include
  exact 4096 × 105-column values, row/byte/value clamping, runtime changes,
  discovery failures, uncertain write outcomes and absence of tail replay.
