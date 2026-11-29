# Intent

Date: 2026-11-29. Author: Claude Code. Requestor: user in this chat
("Query-farm/adbc_scanner updated their code"). Base: `4ff23edc`.
Status: implemented on branch `claude/adbc-scanner-update-06a07d`; CI pending.
See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

Upstream `Query-farm/adbc_scanner` `v2.0` moved 17 commits past this
repository's CI pin `b7cd0afb`, ending at `ec1f2c2c06`, which merged
[adbc_scanner #22](https://github.com/Query-farm/adbc_scanner/pull/22) on
2026-11-29. Three changes affect this project:

- Tables in a `READ_ONLY` attachment are now read in autocommit through the
  driver's `ExecutePartitions` / `ReadPartition`. Only `NOT_IMPLEMENTED` falls
  back to one stream; any other driver refusal fails the DuckDB query. Our guide
  and OLAP harness both attach `READ_ONLY`.
- PR #22's opt-in `scan_threads` ATTACH option was removed before merge. The
  OLAP harness still emits it for `duckdb_adbc_scan_threads` above one.
- The scanner now fetches Apache's signed ADBC 25 tarball, so our CI
  source-pin script no longer applies. It would fail on the new overlay.

Follow the new scanner in CI, document how it behaves with Redis, and test
partitioned reads. Exclusions: no driver behavior changes, no benchmark reruns,
and no relabeling of historical measurements taken with earlier scanner builds.
