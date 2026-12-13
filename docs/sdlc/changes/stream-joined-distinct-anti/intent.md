# Stream grouped distinct counts across inner joins

Albert Wong requested this performance work on 2026-12-13. The driver baseline is `34701123`.

TPC-H Q16 filters parts, joins their suppliers, excludes suppliers selected by an uncorrelated subquery, and counts distinct suppliers per part group. The scale factor 0.1 run measured 331.36 ms on Redis and 46.54 ms on PostgreSQL.

Reuse the existing Arrow-backed streamed join and count typed distinct keys as rows arrive. Preserve exact SQL behavior for NULLs and input duplicates.

[Specification](spec.md) · [Verification plan](plan.md)
