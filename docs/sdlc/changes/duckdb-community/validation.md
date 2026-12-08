# Verification and review

Date: 2026-10-20. Author: Codex. Status: local checks passed; remote CI and
maintainer review pending.
See [intent](intent.md), [spec](spec.md), and [plan](plan.md).

- Local environment: macOS arm64, DuckDB 1.5.6, disposable Redis Open Source
  8.6.2 with Search on localhost:16389. Driver source baseline e8fddea.
- `python -m pytest -q python/tests/test_duckdb.py`, with RUN_DUCKDB_TESTS=1,
  telemetry opt-out and the disposable URI: 1 passed. This exercises current
  community adbc_scanner reads, joins, ingestion, direct writes, READ_ONLY and
  transaction rejection. Every SQL block in the new upstream Redis guide was
  also executed, fully fetched and cleaned up with a fixture orders table.
- Native extension built with CMake/Ninja and pinned Go 1.26.6; loaded by
  Python DuckDB 1.5.6. `python -m pytest -q duckdb-extension/test`: 16 passed.
  Values and physical Arrow schema match an independently created 10,003-row
  fixture. Checks include LIMIT/empty/count/filter/join behavior, read-query
  guards before connecting, invalid arguments, repeated prepared execution,
  external-access rejection, connection/stream failure cleanup and schema drift.
- The distributable extension with DuckDB statically linked also passed all
  16 integration tests. The dynamic extension compiled against the community
  registry's exact DuckDB 2.0 source commit
  d54cbbe3df17e8e5ce68312f483b4155836112aa, after adapting the binding column
  identifiers, interruption API and extension-link configuration.
- Offline SQLLogicTests on both DuckDB 1.5.6 and the registry's DuckDB 2.0:
  1 test case, 6 assertions passed on each, with
  no skips. The test uses the local extension repository with dynamic loading
  enabled and a temporary extension directory.
- `python duckdb-extension/verify_cli.py` against both DuckDB 1.5.6 and the exact
  DuckDB 2.0 registry build: 12 scenarios passed on each, checking every value
  of 10,003 rows with NULLs,
  Unicode, booleans, decimals and dates. It also checks local count/sum,
  filters/projections, joins, LIMIT/empty scans, SELECT CTEs/set operations,
  rejection of scripts/external access, streaming errors and repeated prepared
  execution. This uses the matching CLI rather than a Python wheel.
- Community registry `scripts/build.py` parsed the single descriptor for
  DuckDB v2.0.0. The descriptor excludes Windows, Wasm and musl and pins the
  public implementation source. Submission:
  [#3157](https://github.com/duckdb/community-extensions/pull/3157).
- [Source PR #344](https://github.com/alberttwong/redis-adbc-driver/pull/344)
  has remote Linux registry-API compilation passing. Broader CI was still
  running when recorded. No unobserved platform results or maintainer approval
  are claimed. The source PR includes native Linux/macOS build checks.

Self-review covers ownership/destruction order, partial initialization,
schema validation, query rejection before connection, TLS URI handling and
external-access checks. No human maintainer review or approval is implied.
The extension reads only; network calls remain subject to driver timeouts.
Historical project-wide Go/ADBC validation has not been rerun for this change.

## CI version-stamp correction

The Linux amd64 native job on source commit 298c67c built the extension but
stamped it for DuckDB v0.0.1: its shallow submodule checkout did not expose the
v1.5.6 release tag. Python DuckDB 1.5.6 correctly rejected that binary before
any integration test could run. Its SQLLogicTests had also silently skipped
because the extension could not be loaded.

The native job now takes its Python package version and explicit
OVERRIDE_GIT_DESCRIBE from one DUCKDB_TEST_VERSION value. The registry API job
also explicitly stamps its pinned source as v2.0.0. The loader's version check
remains enabled. Offline SQLLogicTests now use an explicit build repository
and temporary installation directory, and CI rejects an all-skipped result.
Local reproduction used a depth-one checkout of the pinned DuckDB commit with
no tags (`git describe --tags --long` fails). With the explicit version, the
extension built as v1.5.6 and all 16 integration tests passed against the 1.5.6
wheel. The offline runner passed 6 assertions and the new log guard accepted
that result. Workflow YAML and the Makefile's generated CMake command were
also checked. Verification of the corrected GitHub run is pending.

## Registry status check (2026-12-07, #757)

[#757](https://github.com/redis/redis-adbc-driver/issues/757) found two passages
still describing the registry before
[duckdb/community-extensions#3815](https://github.com/duckdb/community-extensions/pull/3815)
merged. The registry entry has since moved twice more: to 0.0.32 and, on
2026-12-05 (community-extensions commit `711b0483`), to 0.0.34 at extension
commit `5a81f28`. Checked from two fresh EC2 Ubuntu 24.04.5 hosts (glibc 2.39),
linux_amd64 and linux_arm64:

- **Public page.** The [extension page](https://duckdb.org/community_extensions/extensions/redis_adbc.html)
  describes 0.0.34, and its compatibility matrix lists builds for DuckDB 2.0.0
  and 2.0.1 on Linux AMD64, Linux ARM64 and macOS ARM64, and none for 1.5.5,
  1.5.6, macOS AMD64, Windows or WebAssembly.
- **DuckDB 2.0.1** (CLI release binary and Python `duckdb` 2.0.1):
  `INSTALL redis_adbc FROM community` installed `v0.0.34` from `community` on
  both platforms. `LOAD redis_adbc` failed on both with
  `cannot allocate memory in static TLS block`.
- **DuckDB 2.0.0** (Python `duckdb` 2.0.0, linux_amd64): the registry served the
  older 0.0.31 build, which reports `v0.1.0` (it predates version stamping), and
  `LOAD` failed the same way.
- **The binaries.** `readelf` on the installed 2.0.1 builds shows a static-TLS
  segment of 2,712 bytes (linux_amd64, `FLAGS STATIC_TLS`) and 2,784 bytes
  (linux_arm64).
- **Not checked.** macOS (the registry host is outside this workstation's
  network allowlist), Linux distributions with another glibc, and whether the
  extension's GitHub release binaries load on these hosts (checked the next
  day; see below).

`docs/duckdb.md`, `docs/driver-reference.md`, `docs/integration-installation.md`,
`docs/setup.md` and the support table now describe that state and keep release
binaries or a source build as the Linux path. Release binaries after `v0.0.32`
are named for DuckDB 2.0.1, as the release assets show. The `LOAD` failure is
reported to the extension as
[redis-adbc-duckdb#26](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/issues/26).

### Release binaries v0.0.34-1 (2026-12-08 UTC)

The extension's GitHub release
[v0.0.34-1](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/releases/tag/v0.0.34-1)
was checked on two new EC2 Ubuntu 24.04.5 hosts (glibc 2.39), linux_amd64 and
linux_arm64, with the official DuckDB 2.0.1 CLI (`8d78114e90`) and Python
`duckdb` 2.0.1:

- **Registry control.** `INSTALL redis_adbc FROM community; LOAD redis_adbc`
  still failed on both hosts with `cannot allocate memory in static TLS block`.
- **Release archives.** `redis_adbc-v0.0.34-1-duckdb-v2.0.1-linux-{amd64,arm64}.tar.gz`
  matched their published SHA-256 files.
- **Load.** `duckdb -unsigned` loaded each release extension by path, and
  `duckdb_extensions()` reported `v0.0.34-1`, loaded. Python with
  `allow_unsigned_extensions` loaded it too.
- **Query.** Against open-source Redis 8 (`redis:8` container, ACL user),
  `redis_adbc_scan` returned the row of a constant query in the CLI
  (`SELECT 1 AS one, 'ok' AS s`) and in Python (`SELECT 1 AS one`).
- **The binaries.** `readelf -lW` shows a TLS segment of `0x50` (80) bytes on
  linux_amd64, which still has `FLAGS STATIC_TLS`, and `0x58` (88) bytes on
  linux_arm64, against 2,712 and 2,784 bytes for the registry builds. The small
  block fits glibc's static-TLS reserve, so the registry's build toolchain or
  linked libraries, rather than the extension code, are the likely difference.
  No `GLIBC_TUNABLES` override was used.
- **Not checked.** macOS, a Redis Software endpoint, and any query that reads a
  table: the constant queries check connection, authentication and result
  streaming only.

These results were added to
[redis-adbc-duckdb#26](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/issues/26#issuecomment-7501708207).
