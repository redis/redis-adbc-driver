# Intent

A covered NOT EXISTS query can already build a complete inner membership
bitmap. It still fetches and decodes the outer HASH rows that the bitmap
rejects. Use the native filter to avoid returning those rows and keep the
driver's residual expression.

Requested Dec 12, 2026. Driver baseline `9f6f1bb0`.

[Specification](spec.md) · [Verification plan](plan.md)
