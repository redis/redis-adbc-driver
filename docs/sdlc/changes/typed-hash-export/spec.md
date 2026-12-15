# Contract

Add an optional, readonly typed HASH batch export. Authorize the complete native HMGET command/key before accessing each row. For dense non-expiring managed HASHes, copy selected values directly into Arrow builders during a bounded synchronous ScanKey traversal, emitting each requested slot once and using bounded HashGet for unseen/missing fields. Preserve sparse/expiring/wrong-type/denied behavior and exact binary row identity.

Numeric fields return Int64 values only when strict signed-decimal parsing succeeds. Binary fallback columns preserve NULL, legacy encodings, malformed values and SQL decode/error/default semantics. Row ID, deletion and default-marker fields remain binary. Validate IPC schema, key ordering, and mutually exclusive numeric/fallback values before consumption. Keep narrow and native consumers unchanged. Optional capability absence uses binary HMGET; a completed unknown-command/NOPERM refusal can fall back after releasing collected records and draining replies. Never fall back from malformed IPC or uncertain transport errors.

Repeat the same fresh-worker/connection/full-fetch/IPC-output/shutdown benchmark: two dedicated hosts, one warmup plus six alternating measured exports per engine per host, full typed-value equality, Software RAM active verified 4x QPF, original CPU/memory/namespace/TLS profiles. Preserve original results and report any upstream baseline changes honestly.

See [intent](intent.md) and [plan](plan.md).

Typed requests allow 1024 keys, 512 fields and 1 MiB request with the existing
8 MiB IPC ceiling and bounded refusal splitting. Binary requests retain 256 keys.
Numeric fallback arrays may use physical Arrow Null when no raw exceptions occur;
consumers must handle that physical type explicitly.
