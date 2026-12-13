# Specification

Bind each dimension's key columns once per serial Arrow fact page. A
one- or two-column probe can read directly from integer-backed storage
when every key component is an integer or Boolean. Their canonical
keys are the stored integer values. NULL and absent components
produce a missing join key. The existing dimension hash maps and
chain traversal retain duplicate ordering and the outer-join behavior.

The general key path handles temporal keys, mixed storage and wider
keys. Set `REDIS_ARROW_COLUMNAR_TYPED_JOIN_KEYS=0` to use that path
for all keys. Query traces report actual typed hash lookups as
`columnar_typed_join_key_lookups`.

[Intent](intent.md) · [Verification plan](plan.md)
