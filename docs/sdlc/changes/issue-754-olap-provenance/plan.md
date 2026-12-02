# Plan

2026-12-02 (base main `0bb7754c`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Counts:** take SF 0.1 counts from the [SF 0.1 record](../sf01-flex-suites/validation.md) and measure SF1 counts in the local SF1 sources.
2. **Tests first:** add `benchmarks/olap-release/test_provenance.py`; confirm it fails on main's harness and show main's metadata for an SF 0.1 source with a library override.
3. **Fix:** `run.py` (option, source path, check, metadata), `isolation.py` (library, GetInfo, worker provenance, worker argument), `supervise.py`. Update `test_flex_compaction.py`'s setup fakes for the check and the library.
4. **Docs:** the harness README.
5. **Verify:** the harness suite as CI runs it.
