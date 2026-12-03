# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

- **Redis Open Source:** a disposable TLS-only `redis:8.6.2` container (Redis
  8.6.2, Search module 8.6.0), started with `scripts/start_partition_tls.sh` in
  Docker Desktop on an Apple-silicon Mac. The client is the host's Go
  toolchain, through the Docker published port. `search-max-aggregate-results`
  was set to 2147483648, as the darwin-arm64 job does before its test step;
  the script itself sets 137.
- **Redis Software:** the Flex and RAM test databases described in
  [flex-test-harness's validation](../flex-test-harness/validation.md#fixture),
  with clients in Linux containers in the server's network namespace. Their
  users have full access. Software refuses `ACL SETUSER`, so the ACL tests
  skip there.

## Reproduction (old code)

On Open Source at `3ab5042d`, with only `TestACLFlexReadOnlyUser` added, the
read-only user's `adbc.redis.flex=true` connection failed:
`I/O: [redis] Flex capability probe failed: NOPERM User it_acl_flex_ro has no
permissions to run the 'FT.CREATE' command`.

## Tests

- **Unit** (`env -u REDIS_URI go test -count=1 -p 1 ./...`): every package
  passed, including `TestFlexCapabilityPermission`, `TestFlexTableRequired`,
  `TestFlexRejectsUnsupportedCapabilities` and the Function manifest and
  read-only audit tests.
- **Open Source, `TestACL*` and `TestFlex*`:** 50 passed, 17 skipped, none
  failed. Every skip needs a Flex or Software endpoint, or an opt-in profile.
- **Open Source, the three `TestACLFlex*` tests** (after adding
  `TestACLFlexCapabilityProbe`): all passed.
  - `TestACLFlexReadOnlyUser`: the read-only user's `true` connection reported
    `true`, its five reads returned the expected rows, its `INSERT` got the
    reader's write refusal, and it logged no ACL denial and left no probe
    index. Its `auto` connection reported `false` and got: `table
    "public"."it_acl_flex" was created in Flex mode: plain-index tables
    require adbc.redis.flex=true; this connection's Flex detection was
    inconclusive, so it uses default mode (a user who may not create and drop
    the detection index must set the option)`.
  - `TestACLFlexCapabilityProbe`: the driver user ran the probe; the other two
    users skipped it. The first run of this test failed only because its raw
    client sent `CLIENT SETINFO`, which these users may not run; the test now
    disables it, as the driver does.
- **Open Source, full suite** (`go test -count=1 -p 1 -timeout=30m -v ./...`,
  with `REDIS_PARTITION_CAP_TEST=1`, as the darwin-arm64 job runs it), 1043 s:
  every package passed. At the top level 1673 tests passed, 439 skipped and
  none failed. #788's run on the same kind of fixture had 1670 passes; the
  three new ones are `TestACLFlexReadOnlyUser`, `TestFlexCapabilityPermission`
  and `TestFlexTableRequired`. This run was compiled before
  `TestACLFlexCapabilityProbe` was added. All 16 `TestACL*` tests in it passed.
  Every skip is an environment gate: 309 need `REDIS_SNAPSHOT_URI`, 33
  `REDIS_SNAPSHOT_CLUSTER_URI`, 8 `REDIS_FLEX_URI`, and the rest opt-in
  profiles and helpers.
- **Software Flex, focused** (`-run 'TestFlex|TestACL' -v .`): 46 passed, 21
  skipped, none failed. They include `TestFlexAutoDetectOnFlex`,
  `TestFlexProbeNoMetadata` (now also checking that a full-access user runs
  the probe) and `TestFlexMode` (under its earlier name).
- **Software Flex, full suite** (`-count=1 -p 1 -timeout=30m -v ./...`), 774 s:
  1314 passed, 782 skipped and 17 failed at the top level. The failures are
  the same 17 tests as in #788's run (#784's 15, #785's one and the #577
  disk-index capacity refusal, here `SEARCH_DISK_CREATION Cannot create disk
  index: write-buffer budget exceeds …`); see
  [flex-test-harness's validation](../flex-test-harness/validation.md#full-suite-on-flex).
  Against #788's 1312 and 780, the two extra passes are the new unit tests and
  the two extra skips the new ACL tests, which need `REDIS_URI`.
- **Software RAM, full suite** (`-count=1 -p 1 -timeout=30m -v ./...`), 520 s:
  every package passed. At the top level 1961 tests passed, 152 skipped and
  none failed. Against #788's second RAM run (1959 and 149), the two extra
  passes are the new unit tests and the three extra skips the ACL tests that
  Software's `ACL SETUSER` refusal skips. `TestFlexAutoDetectOnRAM` passed.
- `gofmt -l` printed nothing, `go vet ./...` was clean, and
  `go run ./internal/cmd/genfunctions -check` passed.
- **After merging main with #792** (`e9b8e274`): `gofmt -l`, `go vet ./...`
  and `genfunctions -check` were clean again, the unit-only pass passed, and
  the focused Software Flex run (`-run 'TestFlex|TestACL' -v .`) had 46
  passes, 22 skips (the three `TestACLFlex*` tests among them) and no
  failures. The full suites weren't rerun; #792 changed only names and text.

## Limitations

- Restricted users were tested only on Open Source. On Software,
  `redis.acl_check_cmd` was exercised only by full-access users.
- OSS Cluster wasn't run; the check is sent to the node that would receive
  the probe.
- No restricted user read a Flex table on a Search on Flex database: the
  Open Source tests use Flex mode on RAM Search.
- No benchmarks were run.
