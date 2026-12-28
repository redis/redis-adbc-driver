# Flex native validation follow-up — specification

2026-12-28 · Baseline `de0efc63`

- Managed materialized views on Flex create and refresh under the existing
  snapshot protocol. Their plain indexes and rows publish together. Readers
  retain the previous generation until their pins release, and catalog
  discovery reports the materialized-view type. Refresh publishes the new
  generation's TAG and NaN facts.
- Balanced planning uses the existing count-only visibility masks on Flex.
  It excludes superseded versions and tombstones, retains full row-ID coverage,
  and keeps the request, time and mask bounds. It falls back to equal-width
  ranges when advisory balancing exceeds the bounds. Managed Flex readers
  traverse exact directories, which require no Search aggregate result cap.

See the [intent](intent.md), [plan](plan.md), and the [preceding PR](https://github.com/redis/redis-adbc-driver/pull/1221).
