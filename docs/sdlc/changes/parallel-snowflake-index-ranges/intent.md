# Read fewer rows in parallel snowflake joins

A filtered RAM snowflake input can use Search to estimate the number of matching rows, then switch to parallel directory reads and decode all the rows. Keep the selective candidate query within disjoint worker ranges when index enumeration can spare enough HASH reads to justify itself.

[Specification](spec.md) · [Verification plan](plan.md)
