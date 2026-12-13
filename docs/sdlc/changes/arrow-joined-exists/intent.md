# Reuse projected keys across joined EXISTS predicates

Draft on December 13, 2026, from driver `bdbf8f18` for the TPC-DS performance study.

Reduce repeated join work and transfers when the statement compares many outer keys to a selective inner join. See the [contract](spec.md) and [verification plan](plan.md).
