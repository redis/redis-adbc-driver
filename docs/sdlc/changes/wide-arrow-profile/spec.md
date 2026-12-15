# Contract

Retain the prior deterministic fixture, matched worker/connection/full-fetch/IPC-output/shutdown clock, one warmup and six alternating measured exports per engine per host. Run Redis Software RAM with verified active 4x QPF and the same CPU/memory/TLS/namespace profile. Compare the prior candidate and new candidate on unchanged fixtures where practical; PostgreSQL ADBC stays the matched reference.

Use CPU/allocation profiles and module counters outside primary timing. Preserve snapshot identity/deletion checks, exact stored values/defaults, ACL checks, native errors, cancellation, cursor cleanup, Arrow ownership and bounded producer/consumer overlap. Never retry uncertain mutations or failed timed exports. Retain rejected changes and label experimental timings honestly.

See [intent](intent.md) and [plan](plan.md).

The first driver candidate retains binary IPC records through the existing one-page lookahead, removing row interface/string materialization while retaining snapshot identity/tombstone checks in the consumer. It releases records on fetch error/panic, canceled handoff, receive/cancel race, and consumption completion/error. Checked-allocator race tests cover handoff and shutdown ownership.

Profiles of the prior module candidate allocate about 994 MB and 22.9 million objects per export. Sampled allocation profiles attribute about 49% of bytes to Arrow-to-row materialization; append/coerce, decode and garbage collection dominate sampled client CPU. A second driver candidate parses numeric IPC bytes directly into owned scalars (generic fallback for legacy/text/errors) and reuses fused pointer-based compatible integer/text output bindings for managed wide streams without a byte budget. All metadata decode still precedes output coercion; byte-budget behavior and fallback types stay unchanged.
