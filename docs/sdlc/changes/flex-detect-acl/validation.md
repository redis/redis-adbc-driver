# Validation

2026-12-02; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

- **Redis Open Source:** a disposable TLS-only `redis:8.6.2` container (Redis
  8.6.2, Search module 8.6.0), started with `scripts/start_partition_tls.sh` in
  Docker Desktop on an Apple-silicon Mac. The client is the host's Go
  toolchain, through the Docker published port. Before the full suite,
  `search-max-aggregate-results` was set to 2147483648, as the darwin-arm64
  job does before its test step. The script itself sets 137.
- **Redis Software:** the Flex and RAM test databases described in
  [flex-test-harness's validation](../flex-test-harness/validation.md#fixture),
  with clients in Linux containers in the server's network namespace. Their
  users have full access. Software refuses `ACL SETUSER`, so the ACL tests
  skip there.

## Reproduction (old detection code)

On Open Source, at `ec68d0de`:
- `TestACLDriverUser`: `dropping the Flex detection index adbc-flex-probe:…
  failed: NOPERM User does not have the required permissions to query the
  index`.
- `TestACLReadOnlyUser`: `ACL log for it_acl_ro: [command FT.CREATE]`.

These are the darwin-arm64 job's failures. With the old `flex.go` and this
change's `TestACLFlexDetection`, all three users failed: the driver user and
the user without the probe's keys couldn't drop the index and left it behind,
and the read-only user logged the `FT.CREATE` denial.

## Manual permission check

As two restricted users with simplified rules on Open Source (driver keys
`~adbc:*` and `~public:*` with `+ft.create` and `+ft.dropindex`; read-only keys
`%R~adbc:*` and `%R~public:*` without them), `redis.acl_check_cmd` answered:

| User | `FT.CREATE` | `FT.DROPINDEX` | `HGETALL` of the prefix |
|---|---|---|---|
| driver keys, old name `adbc-flex-probe:` | allowed | allowed | refused |
| driver keys, new name `adbc:flex-probe:` | allowed | allowed | allowed |
| read-only, either name | refused | refused | allowed for the new name only |

`FT.CREATE` and `FT.DROPINDEX` don't check the index name as a key, so the key
check is what separates the cases. No check wrote to the ACL log. The driver
user then created and dropped an `adbc:flex-probe:` index.

## Tests

- **Unit:** `TestFlexDetectionReplies`, `TestFlexDetectionRemembered`,
  `TestFlexDetectedWorkerDefaults` and the Function manifest and read-only
  audit tests passed with `REDIS_URI` unset.
- **Open Source, `TestACL*` and `TestFlex*`:** every test passed, including
  the nine ACL tests the darwin-arm64 job reported and the new
  `TestACLFlexDetection`. The `TestFlex*` integration tests skipped for lack
  of a Flex endpoint.
- **Open Source, full suite** (`go test -count=1 -p 1 -timeout=30m ./...`,
  with `REDIS_PARTITION_CAP_TEST=1`, as the darwin-arm64 job runs it), 1047 s:
  every package passed. At the top level 1670 tests passed, 439 skipped and
  none failed. All 15 `TestACL*` tests passed. Every skip is an environment
  gate: 309 need `REDIS_SNAPSHOT_URI`, 33 `REDIS_SNAPSHOT_CLUSTER_URI`, 8
  `REDIS_FLEX_URI`, and the rest opt-in profiles and helpers.
- **Open Source with the script's 137 cap:** an earlier full run failed 12
  tests (for example `FT.AGGREGATE failed: LIMIT exceeds maximum of 137`). The
  same 12 failed on the old code against that fixture, and all 12 passed after
  setting the cap to the job's value.
- **Software Flex, focused:** `TestFlexAutoDetectOnFlex` (detection selects
  Flex mode, no probe index left), `TestFlexProbeNoMetadata` and
  `TestFlexStopgap` passed. `TestACLFlexDetection` skipped.
- **Software Flex, full suite** (`-count=1 -p 1 -timeout=30m ./...`), 767 s:
  1312 passed, 780 skipped and 17 failed at the top level. The failures are
  the same 17 tests as at `ec68d0de` (#784's 15, #785's one and the #577
  disk-index capacity refusal; see
  [flex-test-harness's validation](../flex-test-harness/validation.md#full-suite-on-flex)).
  The one extra skip is `TestACLFlexDetection`, which needs `REDIS_URI`. A
  first attempt without `-timeout` stopped at Go's 10-minute default.
- **Software RAM:** `TestFlexAutoDetectOnRAM` passed. The ACL tests skipped.
- `gofmt -l` printed nothing, `go vet ./...` was clean, and
  `go run ./internal/cmd/genfunctions -check` passed.

## Limitations

- Restricted users were tested only on Open Source. On Software,
  `redis.acl_check_cmd` was exercised only by full-access users.
- OSS Cluster wasn't run; the check is sent to the node that would receive
  the probe.
- The check approximates Search's prefix permission; see the spec's risks.
