# Documented profiles and Cluster API point reads

Default backend discovery reads `COMMAND INFO` on single-endpoint connections
whose Flex mode is decided. The documented trusted-writer profile and the
`redis-adbc check` profile now include `+command|info`. A profile without it
still connects through go-redis and adds one ACL log entry per discovery, like
the existing `+cluster|shards` note. The generated reader policy and SQL RBAC
baselines are unchanged: they already grant `+command` on every endpoint, so
read-only test users now carry those generated topology grants on proxy
endpoints too.

Atomic snapshot point reads remain single-endpoint only. On Cluster API
connections the two regression tests assert the ordinary point-read path:
no atomic request, unchanged rows, and no leftover admission pins. Their
single-endpoint assertions are unchanged.

This is a test and documentation change. Driver behavior is unchanged.

[Intent](intent.md) · [Plan and verification](plan.md)
