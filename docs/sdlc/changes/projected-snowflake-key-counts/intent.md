# Intent

Avoid fetching and decoding individual dimension hashes in a streamed
snowflake join when the dimension contributes one integer join key, its
multiplicity, and a dictionary text column fixed by the predicate.

[Specification](spec.md) · [Verification plan](plan.md)
