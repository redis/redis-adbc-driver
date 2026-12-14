# Specification

Date: 2026-12-14. Source: `0aa53d534c`. Author: Codex. Status: implemented.

Software propagates ACL changes asynchronously to authenticated readers. Each
shared-role reader must independently complete its granted SELECT within the
existing 20-second propagation budget. Only NOPERM can trigger another read;
wrong rows and transport errors fail immediately. Consume and validate the
successful result itself. Preserve denied-table and control-write assertions.

Frozen-plan inspection clients execute real aggregate queries. Resolve socket
timeouts using the driver's existing URI/default policy before creating either
a standalone client or Cluster API clients. Keep explicit URI settings and
finite defaults. Do not change production options, query behavior, fixture size,
known-failure lists, required authorization gates or cancellation tests.

Acceptance: focused RBAC test and wide aggregate test pass against verified
Software 4x QPF; run the latter with the Cluster API and race detector used in
CI. Unit-only checks retain explicit integration skips.
See [intent](intent.md) and [plan](plan.md).
