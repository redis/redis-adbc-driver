# Contract

See [intent](intent.md) and [plan](plan.md).

An independently probed `ARROW.SEGMENT.PUT.V3` accepts at most 128 fields with
Int64, decimal128, dictionary strings and native Arrow timestamps. Older PUT
commands keep their original limits and types. RDB and AOF retain the typed IPC.
PROJECT returns the selected native types, NULLs and exact timestamp unit/time zone.

Fresh eligible managed Arrow ingestion in fastest captures a full supported projection within
existing capture, page, byte and module memory budgets. Sorted reducer pages and
separate insertion-ordered pages share the generation's registered ownership,
write fences, pins, and reclamation. Unsupported or partial coverage stays on HASH.
Insertion manifests retain scan coverage and page counts, without unused range
bounds or reducer statistics. Compatible bare output columns retain decoded Arrow
buffers; narrow integers/dates and dictionary strings convert once per column.
Byte budgets or coercions keep the original scalar output path. Existing
generations are not backfilled; reads without these pages keep HASH.
No row ID is inferred from a public column or sorted segment position.

Fastest eligible single-generation full scans use insertion pages with no extra
opt-in. Overlays, partitions, limits, predicates and retained/private sources retain
the existing path. Initial definite optional-command refusal can fall back; lost
replies and failures after output starts abort. Full 105-column correctness,
NULLs, timestamp units/time zones, insertion order, bounded output, ACLs and fallback
must be tested with Software and verified active 4× QPF.
