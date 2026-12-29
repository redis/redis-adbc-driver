# Preserve live SQL reads after Flex TAG indexing failures

2026-12-28 · Baseline `50d4ed00` · Requested by Albert Wong

A live table accepts a UTF-8 value whose character straddles the 4,096-byte
TAG boundary. An equality SELECT returns the row on RAM but fails on Flex
because FT.INFO reports a TAG indexing failure. Flex live SQL already
checks predicates against the original HASHes and can use the same source
when an unusable TAG posting is the only reported index failure.

See the [specification](spec.md), [plan](plan.md), and
[MOD-22185](https://redislabs.atlassian.net/browse/MOD-22185).
