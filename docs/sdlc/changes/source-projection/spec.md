# Presence-aware source projection contract

The fastest Arrow backend discovers `ARROW.HMGET.PRESENT` independently.
It selects this command for consecutive keys with the same nonempty Redis
hash tag and bounded packed fields and request data. Profiles and older
modules without the capability retain the existing source reader.

The module returns a binary key, a non-null Boolean presence bit and one
nullable binary column per requested field. Each key is in request order.
A missing key has all NULL fields. A present HASH may also have all NULL
fields. The driver validates layout, key order, row count and complete IPC
framing. SQL continues to own type handling and residual predicates. Live
registration checks remain before and after reading source rows.

Only recognized complete server refusals trigger the original per-key
reader. It handles wrong types and missing HASHes under the existing
semantics. Transport, cancellation and malformed IPC errors propagate.
