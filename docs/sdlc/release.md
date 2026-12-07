# Release and recovery runbook

## Latest only with assets (2026-12-07)

See the [change record](changes/release-latest-868/intent.md) (#868). A stable
release (`vX.Y.Z`) becomes `releases/latest` only once Release binaries has
attached its assets. Before, it was latest for the 26 to 45 minutes the gates
took, with no assets, and `install_driver.py`, the dbc registry entry and
downstream CI that resolve `releases/latest` found nothing to download.

- **Publish it as a prerelease**, which `releases/latest` skips:
  `gh release create vX.Y.Z --prerelease ...` (or tick "Set as a
  pre-release" in the web form). A stable release published as a full release
  still works: the workflow's first job, `hold`, makes it a prerelease, but it
  is latest until that job starts, usually within a minute.
- **The upload job** attaches the assets, then makes the release a full release.
  It is marked latest unless a newer stable release exists, so rebuilding an
  older tag never takes "latest" from a newer one. Only then does it record the
  release for PyPI publication, which skips prereleases.
- **A failed gate** leaves a prerelease without assets; `releases/latest` stays
  on the previous release. Rerun the failed jobs, or run the workflow by hand
  for the tag; either one makes it a full release after uploading.
- Stable tags always end as full releases; use a prerelease tag such as
  `v0.1.0-rc.1` for a release that should stay a prerelease. Tags that aren't
  stable are left exactly as published, as before.

## Flex REDIS_URI suite gate (2026-12-05)

See the [change record](changes/flex-uri-suite-ci/intent.md) (#841). Release
binaries now calls the [Flex REDIS_URI suite](../../.github/workflows/flex-uri-suite.yml)
at the release tag, and uploads the release's assets only if it passes. The
suite runs the root package's ordinary `REDIS_URI` tests in Flex mode on a
single-node Software Flex database (Flex v2, Search on disk, verified 4x QPF).
It passes only if its failures are exactly those in
[`flex_uri_known_failures.txt`](../../scripts/flex_uri_known_failures.txt). A
run by hand with `skip` passes the same pattern to this suite; tags without the
suite skip it. The workflow also runs nightly on `main`, so a regression shows
up before a release.

## Driver-matched integration releases (2026-11-26)

See the [change record](changes/integration-release-matching/intent.md). The two
destination repositories still own their builds, tests and releases, and driver
releases still do not wait for them. They now follow each driver release:

- **Trigger.** After `publish-pypi.yml` publishes `adbc-driver-redis` X.Y.Z, the
  daily `Driver release` workflow in each repository picks up that latest PyPI
  version. PyPI is the last step of a driver release, so only releases that
  passed this repository's gates are picked up.
- **[redis-adbc-duckdb](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb)**
  builds and tests the extension with driver tag `vX.Y.Z` on Linux amd64/arm64
  and macOS arm64. Only if every platform passes does it move its `driver`
  pin and publish extension release `vX.Y.Z`. The release commits its version
  into the extension source together with the pin. DuckDB users receive that
  driver through `INSTALL redis_adbc FROM community` only after a separate
  community-registry `ref` update.
- **[redis-adbc-integrations](https://github.com/Redislabs-Solution-Architects/redis-adbc-integrations)**
  runs every framework suite against the X.Y.Z wheel from PyPI. Only if they all
  pass does it publish GitHub release `vX.Y.Z` and the same files to PyPI as
  `redis-adbc-integrations` X.Y.Z, requiring `adbc-driver-redis[dbapi]==X.Y.Z.*`.
  PyPI authorizes its `driver-release.yml` workflow and `pypi` environment through
  a Trusted Publisher under the account that owns `adbc-driver-redis`.
- **Nightly.** Both repositories also test this repository's `main` every night,
  so a driver change that breaks them shows up before it is released.

A failed downstream release does not undo the driver release. Treat it as a
compatibility regression: fix it here or in the destination repository, then
publish the next driver release (or rerun the destination workflow after a
destination-only fix).

First matched releases, for driver v0.0.31, ran by manual dispatch on 2026-11-26:

- [redis-adbc-integrations 0.0.31](https://pypi.org/project/redis-adbc-integrations/0.0.31/)
  ([run](https://github.com/Redislabs-Solution-Architects/redis-adbc-integrations/actions/runs/45894168051)).
  Its PyPI files are byte-identical to the GitHub release assets.
- [redis-adbc-duckdb v0.0.31](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/releases/tag/v0.0.31)
  ([run](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/actions/runs/45894304221)).
  It predates committing the version into the source, so its tagged source
  still declares `v0.1.0`. Its registry update is
  [duckdb/community-extensions#3815](https://github.com/duckdb/community-extensions/pull/3815).

## Independent integrations (2026-11-18)

The [native DuckDB extension](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb) and
[Python framework adapters](https://github.com/Redislabs-Solution-Architects/redis-adbc-integrations) own their build, tests and releases.
Driver releases no longer wait for or publish their artifacts. The publication
validator checks the core wheel without requiring framework modules or extras.
The dated workflow descriptions below describe the pipeline before extraction.

## Automatic integration distributions (2026-11-01)

See the [50-tool installation matrix](../integration-installation.md) and
[change evidence](changes/integration-distribution/validation.md).

The updated pipeline retains native/platform/wheel-client gates and adds the
existing DuckDB 2.0 workflow as a release dependency. It uploads the checked
extension binaries and the existing managed native installer with checksums,
alongside native, CLI, wheel and dbc artifacts. The dedicated `publish-pypi.yml`
then runs automatically after a successful `Release binaries` completion. Its
completed-run metadata identifies the stable tag; draft/prerelease or Go-test-skip
rebuilds do not auto-publish. Manual stable-tag retries and description-only
post-releases remain available. A release is complete only after both binary
and PyPI workflows succeed.

Verified in signed-in browser settings: PyPI already authorizes organization
`redis`, repository `redis-adbc-driver`, workflow `publish-pypi.yml`, environment
`pypi`. GitHub's matching environment exists without required reviewers, timer,
custom protection rule or deployment branch/tag restrictions. No setting was
changed. The workflow changes must reach `main` and the first updated OIDC run
must be observed. Historical publication evidence below remains relevant;
its manual dispatch command is now a retry option rather than the normal path.

## v0.0.19 publication follow-up (2026-10-29)

[v0.0.19](https://github.com/redis/redis-adbc-driver/releases/tag/v0.0.19)
contains the native installer/checksum, native libraries and CLI archives,
Python wheels, and flat dbc packages/catalog. All 27 release assets and the
tagged native/distribution/wheel validation passed. The
[clean installation record](changes/release-0019/validation.md) covers macOS and
Linux DuckDB setup, real upgrade and uninstall, plus the published dbc package.

The Python publishing validator was corrected in
[PR #243](https://github.com/redis/redis-adbc-driver/pull/243) to accept standard
wheel `.data` install layouts. The next publication attempt reached PyPI but
returned `invalid-publisher`. The user added a GitHub trusted publisher at the
[project publishing settings](https://pypi.org/manage/project/adbc-driver-redis/settings/publishing/)
with owner `redis`, repository `redis-adbc-driver`, workflow `publish-pypi.yml`
and environment `pypi`. The retry succeeded, and
[PyPI 0.0.19](https://pypi.org/project/adbc-driver-redis/0.0.19/) now contains all
three platform wheels. A fresh Python 3.14 install loaded native v0.0.19 and
passed live doctor/manifest checks against verified Software 4x QPF. All PyPI
wheel hashes match their GitHub release counterparts. The dispatch command is:

```sh
gh workflow run publish-pypi.yml --repo redis/redis-adbc-driver --ref main -f tag=v0.0.19
```

The original personal-repository publisher below is historical. Do not rebuild
or rewrite release artifacts to resolve an account-level publisher configuration
error; correct the publisher and retry the same validated release.

## Historical workflow snapshot

Snapshot: 2026-10-20, `6f42461`. Authority for executable details:
[release.yml](../../.github/workflows/release.yml) and
[build-linux.sh](../../go/build-linux.sh). This is a library/CLI distribution
project; no production service deployment pipeline was found.

## Existing release path

The release workflow starts when a GitHub release is published, or on manual
dispatch for an existing tag. It also runs builds/tests for PRs changing the
release workflow or Linux build script, without uploading assets.

- Linux amd64 and arm64 libraries build against glibc 2.28 on AlmaLinux 8.
  The CLI is built without cgo and checked for static linking.
- Linux jobs run Go and ADBC suites on Redis Software and an OSS three-shard
  cluster. Packaged artifacts are validated on Ubuntu 20.04/22.04, AlmaLinux
  8/9 and Amazon Linux 2023 on both architectures, including CLI HASH
  check/copy/adopt where the tagged source includes that CLI.
- macOS arm64 builds the library/CLI, runs Go without a Redis test server and
  checks that the shared library loads. Integration skips there are expected.
- Tarballs include binaries, library headers where applicable, README and
  SHA-256 checksum files. The upload job waits for Linux, platform and macOS
  jobs; it attaches assets using `gh release upload --clobber`.

Manual dispatch can replace existing release assets. It also has a Go test skip
input for historical tags with incorrect tests. Any use must be explicit in the
release evidence; it is not proof that omitted behavior passed.

## Proposed release checklist

1. Identify the exact source tag/commit, changes, compatibility implications and
   actual human release decision. Named approvers are not established locally.
2. Inspect applicable PR checks and the intended release's build/validation
   results. Keep supported platform differences and skips visible.
3. Confirm version-stamped filenames, library load, CLI smoke checks and matching
   checksum files. Link the workflow run and artifacts in the release record.
4. Publish or rebuild only within the authorization for that release. Document
   asset replacement and skipped tests. The workflow starts after publication;
   it is not itself a pre-publication approval gate.
5. Record known limits, user-facing options and an application-specific recovery
   plan for any storage/metadata behavior change.

No environment approval gate or rollback job is declared in this workflow.
GitHub organization settings may add controls; they were not inspected.

## Python publication

`adbc-driver-redis` 0.0.15 was published to PyPI from the existing release
wheels on 2026-10-20. The release run
[39470185455](https://github.com/alberttwong/redis-adbc-driver/actions/runs/39470185455)
passed its platform checks. SHA-256 checksums matched the release files; a fresh
PyPI installation loaded the macOS native library and constructed the Dagster
IO manager. This installation check did not run queries against Redis.

Run `gh workflow run publish-pypi.yml --ref main -f tag=v0.0.15` (substitute
the intended release tag) to publish existing GitHub release wheels. The
workflow runs only on `main`, validates a stable release, the exact platform
set, wheel metadata and checksums, then uses a commit-pinned publishing action.
Already-published files are skipped on retries; PyPI files cannot be replaced.

Trusted Publishing requires these exact PyPI project settings:

- Owner: `alberttwong`
- Repository: `redis-adbc-driver`
- Workflow filename: `publish-pypi.yml`
- Environment: `pypi`

Configure these at the project's
[publishing settings](https://pypi.org/manage/project/adbc-driver-redis/settings/publishing/).
The job requests `id-token: write` for publishing. No PyPI API token is
stored in GitHub. The GitHub `pypi` environment exists without required
reviewers or branch restrictions; the workflow enforces its `main` restriction.
The publisher is registered in PyPI. A successful OIDC run must be verified
separately before claiming tokenless publication works.

## Recovery limits

For a consumer binary regression, preserve the failing version, query/repro,
logs and asset checksums. Reproduce against a disposable database. Propose a
revert or fix through review and validate the candidate before distribution.

Returning a consumer to a prior known-good driver is a candidate recovery action,
not a guaranteed data rollback. First verify that the older driver understands
the current metadata/row/index layout and that the affected application can
reconnect safely. Binary replacement cannot undo deleted HASHes or a completed
schema/data operation. Use a deployment's own verified backup/restore procedure
when data restoration is needed; none is supplied by this checkout's RAM-only,
nonpersistent local test setup.

Preserve faulty release evidence rather than rewriting tags or deleting assets
as a diagnostic shortcut. Link any incident to [maintenance](maintenance.md)
and the next change's intent.
