# Redis-style Arrow command migration: specification

Date: 2026-12-16. Status: implementation and validation.
See [intent](intent.md) and [plan](plan.md).

Use HSET instead of HINSERT, HFILTER/HCOMPUTE/HAGGREGATE instead of HASH-prefixed
variants, HSCAN.CANDIDATES instead of HASHCANDIDATES, and SEGMENT.SET instead of
SEGMENT.PUT, preserving suffixes. Search test ingestion uses HSET.IPC or JSON.SET
without the former INGEST mode argument. Already conforming command names stay.

Capability probes and exact native-refusal classifiers must refer to the same
commands used for execution. Missing optional capabilities retain existing safe
native fallbacks. Do not replay uncertain writes or add aliases for removed names.
Regenerate/check the Redis Function inventory after changing publication bodies.

Software package setup must validate semantic/integer version agreement and the
required renamed commands instead of accepting only obsolete 0.3–0.12 releases.
Validate on a dedicated Redis Software fixture with verified active 4x QPF,
effective Search workers and routing. Cover optional Arrow execution paths as
well as the default suite; report skips and unrelated failures explicitly.
