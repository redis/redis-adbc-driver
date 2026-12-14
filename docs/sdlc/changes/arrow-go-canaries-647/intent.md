# Intent

Requested 2026-12-07: work on [#647](https://github.com/redis/redis-adbc-driver/issues/647). Base: `4a641e2f` (main). Status: local change, second part of the issue. See [spec](spec.md), [plan](plan.md), [validation](validation.md). The first part, dropping the run-end placeholder, is [arrow-go-workarounds-647](../arrow-go-workarounds-647/intent.md) (PR #670).

The rest of #647 waits for an arrow-go release containing [apache/arrow-go#1550](https://github.com/apache/arrow-go/pull/1550), [#1570](https://github.com/apache/arrow-go/pull/1570) and [#1600](https://github.com/apache/arrow-go/pull/1600). All three are merged on main (by 2026-11-18). The latest release on 2026-12-07 is still v18.9.0 (2026-11-16), and its tag contains none of them. Until a release ships, the driver keeps its workarounds. Two things can be done now so the later bump is mechanical and cannot hide a regression:

- **Canaries.** For each workaround, a test confirms the pinned Arrow Go still has the defect. When a bump fixes one, its canary fails and names the code to remove in the same change. Today a bump would pass silently and leave dead workarounds behind.
- **Outcome tests and pre-qualification.** Tests cover each case #647 lists, judged by accept/reject outcome rather than by mechanism, so they hold before and after the removal. Then, against Arrow Go main, the workarounds are removed and the tests and C-boundary suites run, to record what still needs care.

Affected consumers: anyone who binds or ingests Arrow through C Data (the shared library, Python, DuckDB) or reads retained partitions. This change modifies tests, docs and the probe builder only; driver behavior is unchanged.

Excluded until the release:
- bumping `github.com/apache/arrow-go/v18`;
- removing the NULL placeholder (`go/arrow_validate.go`), the IPC NULL normalization (`go/partition_retained_ipc.go`) and the Map NULL check (`go/pkg/input_preflight.c`);
- closing #460.

#647 says the sparse-union preflight stays until the importer returns errors. Pre-qualification found that [apache/arrow-go#1696](https://github.com/apache/arrow-go/pull/1696) (merged 2026-11-27, unreleased) does that for short sparse children, which the canary observed. Its description says it also rejects duplicate type codes, which no test here exercises. So those two checks may also go at the next release, after a test confirms the duplicate-code case; the other union schema checks stay until each is shown redundant. #647 stays open.
