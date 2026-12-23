# Managed write undo intent

Requested by Albert Wong on 2026-12-23. Base revision `6c58fb6f`.

Allow an application to undo its last committed write to a managed table using
the previous immutable snapshot. Refuse once a later write changes that table
and preserve the autocommit contract.

The initial implementation exposed explicit retention. The follow-up request
makes eligible ordinary writes undoable by default and keeps only the previous
table version automatically.

The SQL block follow-up asks for private staging until commit. A peer must
never see a partial transfer, and its write to the same table must cause the
block's commit to fail.

See the [specification](spec.md) and [implementation plan](plan.md).
