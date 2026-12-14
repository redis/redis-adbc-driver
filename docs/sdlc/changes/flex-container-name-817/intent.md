# Intent

Date: 2026-12-04. Source base: `17573a06`. Requestor: Albert Wong (issue
[#817](https://github.com/redis/redis-adbc-driver/issues/817)). Author: Claude.
Status: implemented and validated; PR review pending. See [spec](spec.md),
[plan](plan.md) and [validation](validation.md).

## Problem

`go/compose.yaml` fixes the `redis-flex` container name to `redis-adbc-flex`.
Container names are global to the Docker daemon, so a second checkout cannot run
its own Flex fixture even with its own `COMPOSE_PROJECT_NAME`, `FLEX_API_PORT`
and `FLEX_DB_PORT`: `docker compose up` fails with a name conflict, even when the
other checkout's container is only stopped. `flex-setup.sh` also lacks the
ownership check that `software-setup.sh` has, so nothing stops one checkout from
replacing another's trust material or changing its database.

Affected consumers: developers and agents running concurrent worktrees with Flex
fixtures on one Docker daemon.

## Desired behavior

- `FLEX_CONTAINER_NAME` selects the container name; the default stays
  `redis-adbc-flex`, so the documented `--network container:redis-adbc-flex`
  client route keeps working.
- `flex-setup.sh` refuses a fixture that another checkout or Compose project
  owns, before changing anything, and says which variables select a dedicated one.

## Exclusions

`redis-adbc-test` and `redis-adbc-cluster` keep their fixed names; they also
publish fixed host ports and cannot run twice either way.
