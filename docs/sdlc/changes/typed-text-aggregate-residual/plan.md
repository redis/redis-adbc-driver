# Implementation and verification

- Compare Unicode, legacy malformed UTF-8, empty strings, NULLs, and decimal
  predicates against the unchanged SQL evaluator.
- Check rejection of unsupported types, coercions, and substring arguments.
- Run a scalar AVG and complete Q22-shaped grouped anti-join on Redis Software
  with verified 4× QPF, with the feature on and off.
- Compare dedicated EC2 timings, query validation, and the execution receipt.

The pinned revision and the review branch both passed eleven focused Go
test groups on Redis Software 8.8 with verified 4× QPF. The SQL control
returned identical rows and recorded one or more typed residual scans
with the setting on and zero with it off. The isolation collector suite
passed 46 tests with one skip.

[Driver PR #970](https://github.com/redis/redis-adbc-driver/pull/970)

See [intent](intent.md) and [specification](spec.md).
