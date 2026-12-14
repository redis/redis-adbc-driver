# Intent

2026-12-05. Requested by the user in a Claude Code session: "work on github issues 839, 840, 841, 842 until close". This record covers [#840](https://github.com/redis/redis-adbc-driver/issues/840), based on `main` `7706e8fc`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

In Flex mode, a statement with `col LIKE 'prefix%'` on an indexed TAG column sends one `FT.PROFILE` that Search on Flex always refuses. Before pushing `@col:{prefix*}` down, `planWhere` (`go/query.go`) asks `prefixComplete` (`go/tags.go`) whether the index expands every tag of the prefix, and `prefixComplete` profiles the prefix query. On a Flex index (Software 8.2.6-58, `search_on_bigstore`) the server replies `SEARCH_FLEX_UNSUPPORTED_QUERY TAG prefix/suffix/infix queries are not supported on Flex indexes`. The driver takes the error for an incomplete expansion and checks the prefix on every row, so results are correct, but each statement pays one wasted round trip per prefix: the cache lives for one statement. The refusal covers every TAG prefix query, so no prefix can get another reply.

## Desired outcome

- In Flex mode, a TAG prefix is not pushable, decided without asking the server: no `FT.PROFILE`.
- [Flex scope](../../../redis-flex.md) says that TAG prefix, suffix and infix queries aren't pushed down on Flex.
- A test counts the profile calls in Flex mode.

## Exclusions

- Default mode is unchanged: it still profiles each prefix once per statement and pushes it down when every shard's expansion is complete.
- No other predicate's plan changes in Flex mode.
