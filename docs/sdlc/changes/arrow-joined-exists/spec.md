# Joined EXISTS contract

Admit a decorrelated EXISTS with one integer correlation key, a two-table join, and no correlation residuals. Use the existing native grouped join with its projection, snapshot, and group bounds. NULL keys never witness equality. Every other join shape uses the ordinary execution path. If the native attempt declines or fails, the regular evaluator retains its original order and error handling.

See the [intent](intent.md) and [verification plan](plan.md).
