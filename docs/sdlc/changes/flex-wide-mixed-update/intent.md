# Wide mixed-field updates on Flex live tables

Baseline `0b9d049a` (merged #1235) · Requested by Albert Wong

A live UPDATE that sets a wide field and clears another has to apply both
changes to the same HASH. A memory-constrained Flex database can refuse the
original Redis Function before it runs, as in [MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441).

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
