# Contract

Add optional readonly HASHFILTER.TYPED with the established filter semantics and
mixed binary/int64 representation. Filter and projection share the same retained
row image; preserve predicate-first behavior and native HMGET authorization.

Add bounded readonly SEGMENT.PROJECT output from existing immutable typed pages.
Use published, pinned, single-generation projections only when all requested
columns are covered; reject overlays, private output, partial coverage and
unsupported residual/partition semantics. Require an explicit ascending order
matching the first stored field and NULLs-first page order; preserve ordinary
insertion order through HASH reads. Original HASH scans remain the
fallback. Never infer row identity from sorted segment positions.

Keep each optional capability independent of the 44 existing probes after the
main merge; typed filters and segment projection occupy slots 45 and 46.
Benchmark-proven paths activate automatically in fastest via the original
statement context, retaining explicit diagnostic overrides.

The matched wide export keeps its original schema, source, SQL, timing and
resources. Existing projection width/type limits are unchanged, so its full
105-column scan remains a HASH read. Separate regression evidence must prove
segment-only execution for eligible covered columns.

See [intent](intent.md) and [plan](plan.md).
