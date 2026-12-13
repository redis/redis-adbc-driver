# Build grouped LEFT join histograms from projected keys

Albert Wong requested this performance work on 2026-12-13. The source baseline is `34701123`.

TPC-H Q13 already obtains projected order counts, then reads 15,000 customer HASH rows and materializes their per-customer groups. The full scale factor 0.1 benchmark measured 157.03 ms on Redis versus 82.49 ms on PostgreSQL.

Use a complete projected customer keyset when it proves there is one preserved row per non-NULL customer key.

[Specification](spec.md) · [Verification plan](plan.md)
