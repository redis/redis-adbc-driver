# Compact full-join sets integration

Date: 2026-12-13. Status: implemented; human review pending.
Requestor: alberttwong, asking to fix [PR #1074](https://github.com/redis/redis-adbc-driver/pull/1074).
Source: PR head `4a115f391ae91f3b6e5752791750c6cb286cc6b0` and main
`60aa150f`, followed by the compatible main updates through `7714c197`.

Restore mergeability after main added compact item-HAVING capture at the same
native grouped-join dispatch point. Preserve both optimizations and their
existing fallback and error behavior. New SQL behavior, benchmark reruns and
changing either opt-in are outside this integration fix.

See [spec](spec.md) and [plan and validation](plan.md).
