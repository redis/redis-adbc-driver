# Validation

2026-12-07, on `main` `9fd8361d`; see [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

A dedicated EC2 m7i.4xlarge (x86_64, Ubuntu 24.04) in us-west-2, from 22:34 to
23:48 UTC, about $1.00 at on-demand list prices. It is terminated, and its
security group is deleted. It ran CI's layout: four snapshot shards, then three
ordinary shards, each on its own fixture made by `software-setup.sh` with
`SOFTWARE_OSS_CLUSTER=1`. Each fixture had its own Compose project, API port,
database port (12010–12016) and `TMPDIR`. The tests ran on the host through
`software-setup.sh --exec`, as in CI.

Every fixture was Redis Software 8.8.0 with 3 RAM shards. Setup passed its gates
before any test:
- effective 4x QPF (6 Search workers, `mnp` routing, 32 connections);
- `cluster_enabled:1`;
- all 16,384 slots served at `127.0.0.1:<port>`.

`TestExpectedEndpointTopology` passed on both suites with `REDIS_EXPECT_OSS_CLUSTER=1`.

## First full run (before the harness fixes)

The same layout, with the CI runner and no known-failures list, failed 17
ordinary and 35 snapshot top-level tests. Two of the ordinary failures,
`TestFuncRegistryCoversEvaluator` and `TestModernRedisCommandContract`, came from
macOS AppleDouble (`._*`) files in the uploaded tree, not from the Cluster API.
Later uploads excluded them. The rest fell into these groups:
- hooks that missed node-direct Search and WATCH … EXEC (`addTestHook`);
- test-only multi-key `EXISTS`/`DEL` across slots (CROSSSLOT, `perKeyHook`);
- tests that built a single-endpoint store client (`testStoreClient`);
- `TestNativeReaderPermissionRefusal`'s single-client `OnConnect`;
- `TestRangeReadinessChecksAllPrimaries`, which needs distinct primary endpoints
  (now a skip);
- `TestSQLRBACSelect`.

Focused reruns of the remaining failures on fresh fixtures left only
`TestSQLRBACSelect`, which failed in both an ordinary and a snapshot fixture:
`NOPERM this user has no permissions to run the 'cluster|shards' command`
([#883](https://github.com/redis/redis-adbc-driver/issues/883)).

## Final full run

The tree with every change in this record, 23:29:56–23:46:34 UTC. Each shard ran
`ci_go_suites.py run --known-failures ../scripts/cluster_api_known_failures.txt`
and exited 0. Then `ci_go_suites.py verify --reports <the 7 reports>
--known-failures scripts/cluster_api_known_failures.txt` passed:

```text
ordinary: 2236 unique tests completed, 468 skipped (reported explicitly), 1 known failures
snapshot: 994 unique tests completed, 112 skipped (reported explicitly), 0 known failures
```

| shard | tests | passed | skipped | failed | test seconds |
|---|---:|---:|---:|---:|---:|
| snapshot 1/4 | 249 | 223 | 26 | 0 | 477 |
| snapshot 2/4 | 248 | 218 | 30 | 0 | 450 |
| snapshot 3/4 | 249 | 217 | 32 | 0 | 405 |
| snapshot 4/4 | 248 | 224 | 24 | 0 | 408 |
| ordinary 1/3 | 734 | 581 | 153 | 0 | 273 |
| ordinary 2/3 | 752 | 598 | 154 | 0 | 301 |
| ordinary 3/3 | 750 | 588 | 161 | 1 (`TestSQLRBACSelect`, listed) | 302 |

No shard panicked. Skips are reported, not treated as compatibility, and were
not compared with a proxy-fixture run.

## After #885

[#885](https://github.com/redis/redis-adbc-driver/pull/885) (merge `7d592b8e`)
fixed #883. Its validation record reports `TestSQLRBACSelect` passing on a
Software OSS Cluster API fixture converted by hand. Rebasing onto it:

- removed the `TestSQLRBACSelect` line, so the list is empty and any failure
  fails the gate;
- resolved one conflict in `go/sql_integration_test.go`. #885 had added its own
  `addTestHook` next to `cloneStoreClient`. This change keeps
  `cloneStoreClient` and its own `addTestHook`, which also hooks node clients
  that already exist and adds `clusterHooked`.

The full Cluster API suite was not rerun on the rebased tree, and neither were
#885's integration tests; only the local checks below ran on it.

## Local checks

- `python3 -m unittest` for `test_ci_go_suites.py` (17 tests),
  `test_ci_test_matrix.py` (5), `test_ci_parallel_suites.py` (6),
  `test_flex_uri_suite.py` (15) and `test_software_setup_exec.py` (11): all passed.
- Mutation checks: each of four edits that weakened the known-failure checks
  failed `test_ci_go_suites.py`:
  - the shard's stale-entry rule;
  - the verifier's stale-entry rule;
  - the verifier's refusal of any failure without a list;
  - the verifier's check that a listed test runs on some shard.
- `ruby -ryaml` parsed `test.yml`. The coverage step's shell gave both
  architectures' rows for `schedule` and none for `pull_request`.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`, `gofmt -l` (no output)
  and `go vet ./...` passed.
- The proxy fixture's full suite was not rerun after the `addTestHook` change. On
  a single-endpoint client the helper adds the hook exactly as `AddHook` did.

## Not run

- The workflow on GitHub. Its Cluster API jobs run only on nightly, release and
  manual events, so a pull request doesn't run them.
- arm64. CI runs both architectures.
- A Cluster API endpoint with several distinct nodes.
