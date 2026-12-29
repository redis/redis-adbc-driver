# Bounded Search inventories for ordinary Flex scans

2026-12-29 · Baseline merged PR #1254

Ordinary unmanaged SQL scans fail when a native Flex INKEYS miss needs
membership proof on an application index with at least 4,096 documents.
A point read can prove membership from a larger complete key list
because it reads that list only once.

Let ordinary SQL scans use that same larger proof once and continue
from the returned index keys. This addresses the shared scan failure
across predicates, grouping, sorting, and derived queries.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks native
INKEYS misses. [MOD-22480](https://redislabs.atlassian.net/browse/MOD-22480)
tracks the native aggregate row loss observed while evaluating alternatives.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
