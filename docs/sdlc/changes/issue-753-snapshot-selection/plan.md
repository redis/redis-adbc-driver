# Plan

2026-12-02 (base main `0bb7754c`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Tests first** in `scripts/test_ci_go_suites.py`, failing on main's script:
   - the scan, on synthetic Go source;
   - the repository's known fixture tests;
   - selection;
   - `run_shard` flags and selection;
   - the verifier refusal.
2. **Fix:** the scan, the selection, the run-time flag and the verifier check.
3. **Cross-check** against Go itself: run the whole module without Redis and compare every test that skips on `REDIS_SNAPSHOT_URI` with the old and new selections.
4. **Docs:** `docs/sdlc/validation.md`.
5. **Open:** run the newly selected tests once on a verified Software 4x QPF fixture (this PR's CI does). Then fix or file each failure, starting with `TestManagedCandidatePagesBoundedAndComplete`, and refresh `ci_go_timings.json` from that run.
   - `TestManagedCandidatePagesBoundedAndComplete` is fixed: its bound predated #599's tail page (see [validation](validation.md#follow-up-the-candidate-page-bound)).
   - The timings are refreshed from main's CI run of `d76ee305`, with a new `ci_go_suites.py timings` command (see [validation](validation.md#follow-up-the-timings)).
