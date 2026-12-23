# ADBC identity on Redis connections

2026-12-23. Source commit `a0b53b1c`. Requested by Albert Wong.

Operators can identify Redis connections from the ADBC driver in client
metadata. The driver announces its identity on every authenticated socket.
The retired analytics deployment is outside this change.

[Specification](spec.md) · [Implementation and verification](plan.md)
