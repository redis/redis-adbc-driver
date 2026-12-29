# Validation

2026-12-28 · Redis Software 8.8.0, three primary shards, verified 4× QPF.

Before the change, the live INSERT succeeded on both backends. The
equality SELECT returned the row on RAM and failed with INVALID_DATA
on Flex. Flex FT.INFO reported one TAG indexing failure on the text
field and no failures on the numeric field.

After the change, both backends returned the same row for the equality
SELECT, its full value for a key lookup, one row for COUNT, and the
original value through the live HASH partition reader. Both rejected a
subsequent invalid numeric field. Existing live index failure, index
definition, and partition ownership and evolution checks passed.
The full native ADBC suite passed 584 tests and three subtests on each
backend, with 4 GiB RAM on Flex. The focused Flex regressions also passed
under the race detector.

Raw Search TAG postings are still affected by MOD-22185, and the application
index membership contract is unchanged.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
