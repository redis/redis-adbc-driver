# Validation

2026-12-10. Implementation and review evidence for
[the binding and direct transport](spec.md).

- On the upstream port, the focused integration tests passed against a
  three-shard Redis Software 8.8.0 database with TLS, Apache Arrow for Redis
  0.3.0, and an effective QPF of 4x. The tests covered HASH and JSON indexes,
  exact-value reads, SQL parameter binding, pagination, direct RESP3
  command isolation, and cancellation. Legacy SQL regression tests for
  exact-value scans, LIKE, derived tables and CTEs, and information schema
  passed against the same fixture.
- The Go unit suite and Go vet passed on the upstream port.
- The initial implementation also passed race-enabled integration tests
  against Redis Software 8.6.2 and a Python ADBC DBAPI smoke test through
  the versioned C shared library and `fetch_record_batch()`.
