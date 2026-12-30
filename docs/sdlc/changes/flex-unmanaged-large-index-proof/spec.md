# Complete Search membership at larger cardinalities

A Flex INKEYS miss for a possible HASH triggers an independent index count and a
single match-all NOCONTENT search for one more result than that count. Ordinary
unmanaged SQL scans can reuse the verified inventory, and byte-exact key
lookups verify only the requested keys against it. There is no fixed driver
document ceiling on those paths. Search's configured result limit still
bounds the reply. Application index FILTER and prefixes govern membership.

A refusal, warning, count mismatch or incomplete reply fails the proof.
Retained partitions and import capture continue to use the 4,095-document
per-page bound. Reading an inventory uses memory proportional to the returned
keys, and source HASH values remain live.

See the [intent](intent.md), [plan](plan.md) and [validation](validation.md).
