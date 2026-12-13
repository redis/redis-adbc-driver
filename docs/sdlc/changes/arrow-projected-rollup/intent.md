# Project the deepest rollup groups in Arrow

Draft on December 13, 2026, from driver `71a88646` for the PostgreSQL performance study.

Reduce the facts transferred for eligible projected joins beneath SQL rollups. Use the existing subtotal merger and preserve exact SQL output. See the [contract](spec.md) and [verification plan](plan.md).
