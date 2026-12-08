# Typed aggregate scan inputs (#898)

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: implementation and local/EC2 validation complete; review and CI pending.

Implement [#898](https://github.com/redis/redis-adbc-driver/issues/898) by eliminating intermediate raw row maps at eligible managed scan-to-aggregate boundaries. Leave #679 join-row layout and #899 decimal arithmetic to their separate workstreams. Start from `b3157cec`, whose Go sources match the previous canonical measured merge `dd3fbd25`. Compare a fresh baseline and changed driver on the same preloaded EC2 hosts and preserve the earlier canonical study unchanged. See [spec](spec.md) and [plan](plan.md).

See [validation](validation.md) for measured results and checks.
