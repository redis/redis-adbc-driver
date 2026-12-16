# CI follow-up

Date: 2026-12-16. PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174).
Starting revision: `318bb655`. Status: fixes locally verified; hosted rerun pending.
This supplements the earlier [full integration record](full-integration-validation.md).

## Reproduced failures

The earlier SQL/Python directory runs did not cover every standalone CI harness
or HASH-tool/CLI path. GitHub Actions exposed six failed jobs:

- Linux amd64/arm64 installed-wheel TLS: `check_partition_tls.py` created Arrow
  input without choosing managed mode, so the new live default correctly refused
  creation without an explicit live prefix.
- Driver lifecycle: `no_result_lifecycle.py` implicitly created a live schema
  although its permission, cancellation and Close cases require managed and
  explicitly unmanaged tables. Reproduced locally before the fix, with the raw
  traceback retained privately.
- Go shards: `TestACLAdopt`, `TestACLHashTools`, `TestCheckCommand`, and
  `TestAdoptCommand` exposed a driver regression. HASH inspection/adoption still
  implement managed imports/managed catalog registrations, but inherited
  `redis_live` as their default destination. Inspection reported a destination
  inconsistent with CopyHashes and adoption could not find its managed schema.

## Changes

Apply the same explicit managed-catalog defaults already used by CopyHashes and
native snapshot readers to InspectHashes and AdoptHashes. Preserve caller options
and application source HASHes; ordinary ADBC connections still default to live.
Keep live registration separate. `TestHashToolDefaultsRemainManaged` uses options
without ownership/schema overrides to test inspection, adoption and copying,
including destination, actual SQL results, source preservation and caller-map
immutability. The ordinary live SQL/Arrow test also passes.

Select managed mode in the no-result, partition TLS, retained-result, schema ACL,
and resharding harness connections. Include the isolated worker processes: they
must not depend on the planner's default schema or inherited credentials. Do not
change ACL grants, failure assertions, QPF requirements or capability skips.

## Local verification

Use dedicated Redis Software 8.8.0 RAM with three shards, authenticated verified
TLS and active 4x QPF. `make -C go redis-up` and the Software fixture gates verify
effective Search workers/routing and noeviction. Client: macOS ARM64. No benchmark
or Linux/ARM64 hosted pass is inferred from these local runs.

- New managed HASH-tool regression and ordinary live SQL/Arrow regression: **2
  passed**, no skips, on an isolated snapshot fixture.
- Affected adoption/copy/inspection/ACL and check-command selection: passed.
  Complete `go test -count=1 -v -p 1 ./cmd/redis-adbc`: **11 passed**, no skips,
  including the failing check/adopt commands.
- All-package unit-only suite: passed (integration gates skip without endpoints).
  Shared-library build, `go vet ./...`, Go formatting, Python syntax compilation,
  generated-worker compilation and `git diff --check`: passed.
- Standalone no-result lifecycle on verified Software: **6 permission, 4
  cancellation, 4 Close cases passed**; caller paths agree, complete typed state
  and original application HASHes remain unchanged, and owned resources clean up.
- Schema ACL isolation harness: passed, including both grant forms and protected
  schemas; owned resources removed.
- Freshly built and installed native macOS wheel in an isolated virtualenv,
  without native-library/PYTHONPATH overrides: installed doctor/manifests checks
  passed; `check_partition_tls.py --require-wheel`: **19 partition checks and
  6 metadata checks passed**, with independent credentials and verified
  certificates. Retained-result and cleanup assertions also passed.
- Existing TLS fixture unit tests: **49 passed**.

Raw logs, wheel binaries, endpoint/principal identifiers, fixture metadata and
credentials remain private. Dedicated fixture containers are removed after tests.
Hosted CI status must be checked separately after pushing; no earlier failed job
is represented as a passing rerun.
