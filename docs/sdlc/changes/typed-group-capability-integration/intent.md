# Typed group capability integration

Date: 2026-12-14. Status: implemented; human review pending.
Requestor: alberttwong, asking to fix [PR #1120](https://github.com/redis/redis-adbc-driver/pull/1120).
Source: PR head `bd6ad69c` and main `933183e17`.

Restore mergeability after main appended prefix-key and mixed-WHERE-prefix
capabilities to the same COMMAND INFO inventory. Preserve all three independent
capabilities and the existing opt-in execution paths. No benchmark rerun or
new SQL behavior is requested by this integration fix.

See [spec](spec.md) and [plan and validation](plan.md).
