# Contract

Add optional readonly HASHFILTER.TYPED with the established filter semantics and
mixed binary/int64 representation. Filter and projection share the same retained
row image; preserve predicate-first behavior and native HMGET authorization.

Add bounded readonly SEGMENT.PROJECT output from existing immutable typed pages.
Use published, pinned, single-generation projections only when all requested
columns are covered; reject overlays, private output, partial coverage and
unsupported residual/order/partition semantics. Original HASH scans remain the
fallback. Never infer row identity from sorted segment positions.

The matched wide export keeps its original schema, source, SQL, timing and
resources. Existing projection width/type limits are unchanged, so its full
105-column scan remains a HASH read. Separate regression evidence must prove
segment-only execution for eligible covered columns.

See [intent](intent.md) and [plan](plan.md).
