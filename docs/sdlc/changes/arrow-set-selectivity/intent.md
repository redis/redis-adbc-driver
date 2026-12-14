# Arrow literal-set selectivity

Date: 2026-12-12. Source baseline: `3515b34bf`. Status: implementation.
Requested by the user in a PostgreSQL-inspired TPC-H/TPC-DS/SSB performance study.

The module can execute bounded literal text IN sets, but multiway join costing
ignores those predicates. A selective set can consequently be placed after a
less selective equality filter. Reuse immutable bounded frequencies to order
joins earlier, without changing result semantics or enlarging execution budgets.

See [contract](spec.md) and [implementation and evidence](plan.md). Automatic
projection publication and arbitrary Boolean selectivity are outside scope.
