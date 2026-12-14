# Spec for merged-main SF 0.1 rerun

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: EC2 validation complete; provider cleanup status recorded; human review pending.

Freeze source 4b924c4ddbdc1ba3db09a0a0cca6af12cb2d8584, verify all three requested merge ancestors and canonical dependency/native-library identity. Use three owned EC2 m7g.2xlarge hosts and freshly loaded data so the new #677 TAG mirrors exist. Redis Software RAM must have active verified 4x QPF/effective six workers, mnp/32 connections, noeviction and authenticated TLS/RESP3 before/after. One warm-up and three timed full fetched results for every query and four products, independently validated using existing numeric/order rules. Keep historical evidence unchanged and label fresh-host confounders. SF 1/SF 10 are excluded. Operational identifiers, credentials, licenses and raw logs remain private.

See [intent](intent.md), [plan](plan.md).

See [validation](validation.md) for actual results.
