# Specification

Retain `managed_singleton_cross_plans` and `managed_join_anti_plans` in the
Go metrics structure, JSON output and Python analytical harness inventory.
Keep the singleton-group lowering and contiguous integer-range binder alongside
main's anti-join changes. Neither branch's counter may be dropped or aliased.

Acceptance: conflict-free merge, formatting, Python syntax, Go vet, unit tests,
and focused Software tests after effective 4x QPF verification. The external
Arrow integration test requires its module and must report a skip without it.

See [intent](intent.md) and [plan and evidence](plan.md).
