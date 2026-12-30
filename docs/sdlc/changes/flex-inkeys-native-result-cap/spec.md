# Membership evidence when Search refuses a full reply

A direct native LIMIT refusal supplies the current result limit without a
configuration query. If the independent count equals the limit, require an
exact, warning-free reply at that limit. Above the limit, an ordinary
unmanaged scan or exact-key lookup can verify each unresolved key when the
same application index returns its exact binary key from a bounded
match-all or numeric Search. The numeric search uses a live HASH value to
choose a query on an indexed integer field. Only the returned Search key
establishes membership.

When a required key has no positive proof, return an error for that batch.
A capped or narrowed reply cannot establish that an existing HASH is absent.
An ordinary scan continues its source enumeration after a partial proof.
Retained capture and partition scans keep their existing proof rules.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
