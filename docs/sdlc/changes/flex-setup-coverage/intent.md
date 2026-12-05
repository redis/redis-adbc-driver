# Intent

2026-12-05. Requested by the repository owner as GitHub issue #842, on `main` `1b995195`. It is the follow-up that the [Flex REDIS_URI suite inventory](../flex-uri-suite-inventory/validation.md#follow-ups) (#838) left open. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

On a Flex database, `adbc.redis.flex=auto` puts every connection of the ordinary `REDIS_URI` suite in Flex mode. "Flex" means Flex v2 with Search on disk. Flex mode refuses:
- ALTER TABLE, except a single `RENAME TO` with `adbc.redis.rename_rekey=true`;
- CREATE INDEX and materialized views;
- live HASH tables and foreign indexes.

Since #838, a test that reaches such a statement asserts the exact refusal (NotImplemented, and since #839 SQLSTATE `0A000`) and skips the rest. A test that uses the statement only to build its fixture therefore loses every later check in Flex mode, including checks of features Flex mode supports. On a Flex fixture, 75 top-level tests outside the ALTER, live, materialized-view, rekey and foreign-index files ended at such a skip.

## Desired outcome

- A test that uses a refused statement only for setup builds an equivalent fixture without it in Flex mode, usually by creating the table with its final columns, and runs its later checks there.
- A test about the refused operation keeps its refusal assertion. Where it also checks things that don't depend on the refused step, those run first in Flex mode, and the test ends at the refusal.
- Default mode runs exactly the same statements and assertions, in the same order.

## Exclusions

- No driver changes. A Flex path that fails because of a driver bug keeps its refusal skip and is reported.
- No new shared harness helpers.
- Tests in the ALTER, live, materialized-view, rekey and foreign-index files, which are about refused operations, are not changed.
- No timing or performance claims.
