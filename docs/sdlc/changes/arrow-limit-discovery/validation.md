# Validation and review

2026-12-16 · Driver base `152010d64` · Companion module
`e1377906145025b49fb48069300d7ad4c398b630` (module PR #112).

## Executed checks

- Captured a failing negotiation regression before implementation: the previous
  path returned 128 rows / 1 MiB without discovery when the optional capability
  was absent, instead of requiring the new JSON handshake.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 -timeout=20m ./...`:
  passed all packages. Redis-dependent tests skip in this unit-only pass.
- Focused Software integration without race: new dynamic source matrix passed
  all 16 typed/packed cases. Existing insert configuration, driver reduction,
  option and independent capability cases also passed.
- Focused Software `go test -race -count=1 -p 1 -timeout=15m` selection:
  passed `TestArrowDynamicSourceLimits`, `TestArrowInsertBatch*`,
  `TestPackedHashInsertGuardAndPartialAcknowledgments` and
  `TestArrowThreeTypedDriverOutcomes`, with no selected test skipped.
- `TestArrowThreeUnmanagedTyped` with race: passed exact signed-int64 extremes
  through the unmanaged source path.
- `go vet ./...`: passed.
- `actionlint` 1.7.7 for `.github/workflows/arrow-batching.yml`: passed.
- Documentation staging, `mkdocs build --strict` and `scripts/check_docs.py`:
  passed, including all 46 selected HTML pages and local links/assets.
- Changed Go files formatted with gofmt; `git diff --check` passed.

The owned fixture used Redis Software 8.8, one primary shard, TLS, authenticated
RESP3, RAM/noeviction and active verified 4x QPF, with six effective Search workers.
`software-setup.sh --exec` verified the owned topology/policy before each run.
Clients ran on macOS ARM64 through the Docker-published Software TLS proxy.
This is correctness validation, not performance evidence. No full driver
Software/Cluster API/Flex matrix or new throughput/latency benchmark was run.
Operational endpoints, credentials and raw setup records remain private.

## Review

Reviewed the helper, both source batching loops, capability reply positions and
integration assertions against [intent](intent.md) and [spec](spec.md). Dynamic
settings are routed per request rather than cached globally. Complete request
accounting includes payload, keys and guard bytes; field values constrain rows.
Discovery errors stop with the acknowledged prefix; mutations remain non-retrying.
The existing profile defaults and managed publication paths are unchanged.

The companion module must be deployed with command-routing metadata and the
application's `+arrow.limits` grant before upgrading selected module source
writers. There is no older-module fallback. Read/Search/segment operators retain
their existing driver sizing, and a concurrent setting change after discovery
can still refuse a write. Those limits are documented, not hidden by retries.

The focused CI job uses a dedicated read-only module deploy key, pins the module
source revision, does not export internal build layers/records to public caches
or artifacts, and removes companion source before executing driver tests.
Fork PRs cannot run that credential-dependent job. GitHub CI results belong to
the PR checks and are separate from the local evidence above.

This agent's review is not human approval. Keep the PR draft for maintainer
review; no merge or release is authorized by this record.

## CI credential correction

The first focused CI job failed before module build/tests: HTTPS checkout with
`ARROW_MODULE_RELEASE_TOKEN` returned HTTP 403. The user authorized use of the
local companion repository's access. Installed a dedicated module read-only
deploy key and driver Actions secret `ARROW_MODULE_READ_SSH_KEY`; updated checkout
to use that key without persisting Git credentials. The existing release token
is unchanged, and no personal credential or private key was committed.
