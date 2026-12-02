# Spec

2026-12-01; see [intent](intent.md), [plan](plan.md), [validation](validation.md). This amends the opt-in exemption in [`flex-ssb-compacted`](../flex-ssb-compacted/spec.md#harness-gate); the rest of the gate is unchanged.

**Point-term value** (`point_term_value` in `benchmarks/olap-release/flex_compaction.py`):
- `FT.SEARCH <index> "@<field>:[-inf +inf]" NOCONTENT LIMIT 0 1`, then `HGET <key> <field>` on the matched row HASH. Row HASHes are authoritative.
- No match raises `LookupError` ("no indexed document has a `<field>` value", with `total_results`). So do a missing HASH value ("the matched row HASH has no `<field>` value") and a non-numeric value (`ValueError`).
- `FT.PROFILE` of that point term is unchanged (`NOCONTENT LIMIT 0 0`).

**Content-loading comparison** (`content_loading`), on each exempt index, on the same first NUMERIC column:
- `FT.SEARCH <index> * NOCONTENT LIMIT 0 100` and `FT.SEARCH <index> * RETURN 1 <field> LIMIT 0 100`.
- It is a loss when a document of the NOCONTENT page is missing from the RETURN page, or when the two `total_results` differ.
- A loss is compared once more before it counts, so a document deleted between the reads cannot refuse the gate on its own.
- The index state records `content_loading`: `field`, `page`, `returned`, `missing`, `nocontent_total`, `return_total`, `comparisons` and `ok`. It never records document keys.
- A confirmed loss adds the problem `Search content loading drops documents (RETURN <returned> of <page>, total_results <return_total> of <nocontent_total>); reload the fixture`.

**Refusal.**
- `wait_until_compacted` raises at once, without waiting out its bound, when any inspected index's `content_loading.ok` is false. The message is `Flex Search content loading lost documents after <s> s; refusing to time without waiting further: ...`.
- Other problems keep the bounded wait.
- The per-query recheck (`wait_seconds=0`) refuses the same way.

**Probe failures.**
- Both probes record `<ExceptionClass>: <message>`, truncated to 300 characters, with the index name replaced by `<index>`.
- Problems name no document keys or key prefixes, which keeps the provenance rule.

**Search reads.**
- Every `FT.SEARCH` the gate issues carries `TIMEOUT 30000`, so the server's default (5 s on the 2026-12-01 fixture) does not decide the gate's reads. `FT.PROFILE` is unchanged.
- A reply with a non-empty `warning` raises `RuntimeError("FT.SEARCH warning: ...")`. Under a `return` timeout policy, that is a partial result. So it is a failed check, which keeps the bounded wait, not a confirmed loss.

**Unchanged.**
- Indexes above the exemption limit, and profiles without the exemption, are not compared and read no document content.
- The compaction criterion, table mapping, the 900 s bound, the 15 s poll and the record fields are otherwise as before.

**Testability.** `wait_until_compacted`'s `clock` and `sleep` now default to `None`, which resolves `time.monotonic` and `time.sleep` at call time, so tests can patch them.
