# Intent for Actions reliability

Recorded 2026-12-14 against `146543e2` in response to the request to fix GitHub Actions.

- The [Arrow profile snapshot regression](https://github.com/redis/redis-adbc-driver/actions/runs/49418031350) fails on the standard Software fixture because that fixture has no Arrow module.
- The [Documentation deployment](https://github.com/redis/redis-adbc-driver/actions/runs/49162873684) encountered a previous Pages deployment still in progress.
- The [scheduled Cluster API failure](https://github.com/redis/redis-adbc-driver/actions/runs/49254963348) used a revision before the inspection socket timeout fix in `6784269bc`. Verify that fix on current code.

See the [specification](spec.md) and [plan](plan.md).
