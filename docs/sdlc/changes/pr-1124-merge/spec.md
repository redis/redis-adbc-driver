# Specification

Date: 2026-12-14. Status: implemented.

The benchmark export tuple must contain main's metrics in their existing order,
plus exactly one `deferred_union_two_dimension_orders` entry. The Go metric field,
JSON export, opt-in dimension ordering and existing regression tests must survive
the merge. No new performance claim follows from this repair.

Acceptance: clean merge, Python syntax and exact metric-list preservation,
and passing focused deferred dimension/UNION/composite Go tests without Redis.

See [intent](intent.md) and [plan and validation](plan.md).
