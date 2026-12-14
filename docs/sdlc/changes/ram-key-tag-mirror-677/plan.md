# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Prototype RAM mirrors in `indexCreateArgs`, `keyTagMirrorBudget` and
   `keyTagIndexed`, without mirrors from `indexAttrArgs`.
2. Measure on RAM (Software, 3 shards, 4x QPF), OLTP cases only: key-union
   reads, index memory, load time, single-row writes, and raw Search union cost.
3. Bring the column choice (all integer columns, declared keys only, or an
   option) to the user with the numbers. Decision: all integer columns, as Flex.
4. Fix `unionAlternatives` for mirror unions (found in step 2), with a unit test,
   and re-measure.
5. Update the unit tests and `TestSQLRowValuePushdown`; `gofmt`, `go vet` and
   the unit pass.
6. Run the full Software suite (4 snapshot and 3 ordinary shards) on EC2. Its
   first run found that `keyTagIndexed` read a DML statement's private,
   unindexed output: skip owned segments, add a unit case, update the two
   ALTER tests that count attributes, rerun the failed tests, then the suite.
7. Update `docs/driver-reference.md` and `docs/redis-flex.md`.
