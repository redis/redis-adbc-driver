# Flex native validation follow-up — plan

2026-12-28 · Baseline `de0efc63`

1. Reproduce the four native failures on verified 4× QPF Redis Software Flex.
2. Enable managed materialized views through snapshot publication and restore
   lifecycle and catalog coverage on Flex.
3. Use count-only snapshot visibility for balanced planning and restore
   equal-row-count assertions on Flex.
4. Validate on Redis Software RAM and three-shard Flex. Record the results in
   the [validation report](validation.md).

See the [intent](intent.md), [specification](spec.md), and the [preceding PR](https://github.com/redis/redis-adbc-driver/pull/1221).
