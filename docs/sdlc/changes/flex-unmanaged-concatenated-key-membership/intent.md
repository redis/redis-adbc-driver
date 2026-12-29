# Membership on concatenated SQL keys

2026-12-29 · Baseline `e972ee53` (merged #1253) · Requested by Albert Wong

A concatenated physical key can identify exact candidates in array or
subquery membership and in a literal LIKE pattern. Extend the existing
key proof so the same SQL can read those rows on Flex when native
INKEYS misses indexed HASHes.

[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks
the native membership misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
