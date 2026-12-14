# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read the same-name rename path and the compaction install and selection.
2. On the RAM test database (verified 4x QPF), log the segments around the two reads. Stop the
   compactor, then force compaction at each exposed point to reproduce the failures.
3. Measure the unchanged test at `-count=20`.
4. Pin the renamed generation across the writes. Drain compaction before the same-name rename,
   and compare complete segment lists.
5. Rerun the forced cases and a rekeying-rename mutation, then `-count=20`, `-count=100`, the
   `TestSQLRekey` family and the unit-only pass. Check with `gofmt` and `go vet`.
6. Open a PR that references the flake seen in #788.
