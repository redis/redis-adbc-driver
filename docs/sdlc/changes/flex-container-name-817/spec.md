# Specification

Date: 2026-12-04. Source base: `17573a06`. Author: Claude. See [intent](intent.md)
and [plan](plan.md). User documentation:
[driver reference, Redis Flex](../../../driver-reference.md#redis-flex).

- `go/compose.yaml`: `container_name: ${FLEX_CONTAINER_NAME:-redis-adbc-flex}`.
- `go/flex-setup.sh` checks its tools (docker, curl, jq, openssl, python3), then,
  before generating or replacing TLS material or calling the management API:
  - reads the Compose project name from `docker compose --profile flex config`;
  - inspects every `redis-flex` container of that project (including stopped
    ones) and any container named `FLEX_CONTAINER_NAME`;
  - accepts a container only if its Compose labels name this checkout's working
    directory, this project and the `redis-flex` service; otherwise it exits 1
    with a message naming `COMPOSE_PROJECT_NAME`, `FLEX_CONTAINER_NAME` and
    `FLEX_API_PORT`/`FLEX_DB_PORT`.
- `flex-setup.sh` passes `FLEX_CONTAINER_NAME` and the ports to
  `docker compose up`. Labels are read only; nothing is relabeled or removed.

## Measurable checks

- With `main`, a second checkout with its own project and ports fails with the
  container-name conflict while the first checkout's container is stopped.
- With this change, the same second checkout is refused before Docker changes
  anything, as is another checkout in the default project; with its own
  `FLEX_CONTAINER_NAME` it runs concurrently with the first, both reuse their
  fixtures on rerun, and the Flex tests pass against both at once.
