# Validation

Date: 2026-12-04. Source base: `17573a06` (`main`). Change: `c92a1a38` as tested
(`614cc0b3` after the rebase onto `c17e1155`, which does not touch these files).
Author: Claude. Requestor: Albert Wong. Status: verified on a dedicated EC2 host;
human review pending. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

A dedicated, temporary AWS EC2 `m7i.2xlarge` in us-west-2 (Ubuntu 24.04.5,
Docker 29.1.3, Docker Compose v2, Go 1.27.4), terminated after validation. Four
checkout copies on one Docker daemon: `main` and `mainb` at `17573a06`, `after`
and `afterb` at `c92a1a38`. Image `redislabs/redis:latest`
(`sha256:679d117a…293e6`). Each fixture is `flex-setup.sh`'s single-node cluster
with a Flex database: Redis 8.8.0, `bigstore_version` 2, `search_on_bigstore`,
1 shard, 1,024 MB with 256 MB in RAM, noeviction, TLS. Setup succeeds only after
`software_qpf_4x` verifies effective 4x QPF (6 Search workers, mnp routing, 32
connections). The Linux client ran on the same host over the published localhost
ports. Checkout B used `COMPOSE_PROJECT_NAME=adbcb FLEX_API_PORT=9444
FLEX_DB_PORT=12100`.

## Checks and results

In order, on one daemon:

1. `main` A: `./flex-setup.sh` succeeded; `docker stop redis-adbc-flex`.
2. `main` B (own project and ports): **failed as in the issue**, at
   `docker compose up`: `Conflict. The container name "/redis-adbc-flex" is
   already in use…`, after Compose had created network `adbcb_default`.
3. `after` B, default container name: refused before Docker changed anything:
   `Refusing Redis Flex container redis-adbc-flex: it is owned by another
   checkout or Compose project…` (exit 1).
4. `after` A, same default project `go` but another working directory than
   `main` A: refused by the same check for the stopped `main` container (exit 1).
5. `main` A: `docker compose --profile flex down redis-flex`.
6. `after` A (defaults) and `after` B with `FLEX_CONTAINER_NAME=redis-adbc-flex-b`:
   both set up and ran at once (`redis-adbc-flex` on 9443/12000, project `go`;
   `redis-adbc-flex-b` on 9444/12100, project `adbcb`); rerunning setup for each
   reused its cluster and database (exit 0).
7. Network-namespace route: `docker run --network container:<name>` reached port
   12000 inside each fixture's namespace. (A first attempt ran the Redis image's
   own entrypoint, which starts a cluster instead of the given command; it was
   stopped and rerun with `--entrypoint bash`.)
8. Flex subset, concurrently against both fixtures:
   `go test -count=1 -p 1 -v -run '^(TestFlexMode|TestFlexAutoDetectOnFlex|TestFlexPlainSchema|TestFlexTruncateOwnership)$' .`
   with each checkout's `build/flex-test.env`: all four pass on both (exit 0).

`bash -n go/flex-setup.sh` passes. The full Software suites in the
[#815/#816 validation](../live-rebuilds-815-816/validation.md) ran on this branch
and do not use the Flex fixture.

## Limitations

Only the `redis-flex` service changed; `redis-adbc-test` and `redis-adbc-cluster`
still have fixed names and host ports. The Flex subset is a focused check, not
the full Flex suite. macOS and Docker Desktop were not exercised.
