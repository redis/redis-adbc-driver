# Plan

2026-12-07; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Fixture: `software-setup.sh` and `compose.yaml` `SOFTWARE_OSS_CLUSTER`,
   `scripts/test_software_setup_exec.py` cases, and the topology check in
   `go/endpoint_topology_integration_test.go`.
2. Run the full suite on the fixture (EC2, CI's shard layout) and classify each
   failure as a test-harness gap or a driver bug.
3. Fix the harness gaps: `addTestHook` at every hook site, `perKeyHook`,
   `testStoreClient`, and the native reader and range readiness tests.
4. Rerun the failures, then list the remaining driver bugs.
5. `ci_go_suites.py` known failures (`run`/`verify --known-failures`) with tests
   in `scripts/test_ci_go_suites.py`.
6. `ci_test_matrix.py --cluster-api`, the `test.yml` jobs and gate, and tests in
   `scripts/test_ci_test_matrix.py` and `scripts/test_ci_parallel_suites.py`.
7. A full Cluster API run through `ci_go_suites.py run --known-failures`, then
   `verify --known-failures` on its seven reports.
8. Docs: `driver-reference.md` (fixture), `sdlc/validation.md` (CI facts),
   `CLAUDE.md` (commands).
9. A follow-up issue for the SQL RBAC Cluster API ACL gap (`TestSQLRBACSelect`):
   [#883](https://github.com/redis/redis-adbc-driver/issues/883), fixed by
   [#885](https://github.com/redis/redis-adbc-driver/pull/885). After rebasing onto
   it, remove the list's line and keep #885's `cloneStoreClient` next to this
   change's `addTestHook`.
