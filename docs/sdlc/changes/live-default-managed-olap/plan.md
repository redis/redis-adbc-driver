# Plan and verification

PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174) (draft).

Date: 2026-12-16. Source: `72c3c7f7`. Status: draft PR preparation.
See [intent](intent.md) and [specification](spec.md).

1. Capture constructor-default failures, then resolve implicit defaults whenever relevant options change, including
   deferred C-ABI setters, so option order cannot change behavior.
2. Preserve explicit managed mode in analytical runners, managed-only APIs,
   fixtures and the documented historical Sling recipe. Record project policy.
3. Cover default SQL writes, direct Redis visibility, Arrow append, live schema
   creation, DROP ownership, managed opt-in, explicit schema, and retained reader.
4. Run unit/build checks, verified Redis Software 4x QPF integration checks, and
   focused Python option/diagnostic checks. Record actual outcomes below.
5. Review ownership/lifecycle and compatibility changes; open a draft PR.

## Evidence

The constructor regression failed before the change: ordinary databases and an
explicit custom schema still had managed ownership and disabled live tables.
Focused live/default/schema/Arrow checks passed on Redis Software 8.8.0 with
three shards after software-setup verified effective 4x QPF and noeviction.
Final verification:

- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  passed across all packages; Redis-dependent tests skip without an endpoint.
- `make -C go build` and `cd go && go vet ./...`: passed. Formatting and
  `git diff --check` passed.
- Through `software-setup.sh --exec` on the dedicated Software fixture:
  `TestLiveDefaultSQLAndArrow`, then the default/deferred-option/schema/live
  Arrow and managed declaration/rekey/parallel-aggregate selection: **25
  top-level tests passed**, with no skips. Effective QPF was active scaling
  factor 4, six Search workers, mnp routing and 32 connections; noeviction was
  verified before each run. Endpoint, credentials and fixture artifacts remain
  private.
- Python native C-ABI checks `test_live_mode_is_native_default` and
  `test_collation`: **2 passed** on the same verified Software fixture. This
  exercises ordinary live defaults and an explicitly managed connection using
  the built shared library.
- ClickBench option tests: **5 passed**. OLAP runner option/thread tests:
  **4 passed, 22 subtests passed**. Run these directories separately because
  both contain top-level modules named `diagnostics`.
- Python doctor tests without an endpoint: **33 passed, 3 skipped** (the three
  connected discovery checks). Python syntax compilation passed for changed
  modules. The broader Python integration matrix was not run.

An exploratory `TestSQL` run exposed legacy fixtures resolving unqualified names
in `redis_live`. Those fixtures now explicitly select managed mode. That stale
run was stopped; the affected declaration/rekey/concurrent-writer cases passed
in the clean final selection above. The full SQL suite was not rerun end to end.

Review: inspected default resolution and deferred option order, caller option
preservation, unchanged live/managed ownership paths, DROP retention, managed-only
API defaults, benchmark pinning and source-vs-release documentation. No remaining
finding was identified in those passes; this is agent review, not maintainer
approval. No performance benchmark
was run; no historical measurement is relabeled.


## Full integration follow-up

On 2026-12-16 Albert requested the full SQL and Python integration suites,
fixes for failures, and an update to PR #1174. See the
[full validation record](full-integration-validation.md) for final scope,
commands, counts, skips and failure analysis; it supersedes the incomplete-suite
qualification above. SQL: 451 passed / 33 skipped / zero failures. Expanded
Python: 98 passed / 22 skipped / 6 expected upstream failures. ADBC validation:
583 passed / 1 skipped / 3 subtests passed. All four CI read/write guides pass.


## CI follow-up

GitHub Actions exposed managed default-destination bugs in HASH inspect/adopt and
standalone harness paths missed by the directory suites. See the
[CI follow-up record](ci-follow-up.md) for the six failed-job root causes, fixes,
regression cases and installed-wheel/permission/TLS verification.

## Docker Hub authentication follow-up

The user requested repair and hosted reruns until green. The
[credential-isolation record](docker-auth-ci.md) describes the public-image job
contract, non-mutating implementation, helper/config regression tests, anonymous
manifest probes and workflow lint. Monitor the PR's current head checks after
pushing, fix subsequent actionable failures, and retain every test/QPF gate.
