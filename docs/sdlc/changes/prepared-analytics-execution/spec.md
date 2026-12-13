# Contract

Date: 2026-12-13. Baseline: `57760e22`. Status: implementation.
[Intent](intent.md) · [Plan](plan.md)

`REDIS_AGGREGATE_PREPARED_TUPLES` follows the default-on optimization convention.
At binding, prepare DISTINCT source positions and suffix source positions once.
Direct local column groups with direct aggregate inputs can read source slots
without constructing a source row map, except during retained execution where
scalar accounting stays unchanged. Unsupported expressions retain original
row-map evaluation order. Keys use the identical existing serialization. A full
key reuses its group key only when the mask retains every group expression and
there are no DISTINCT or suffix values. `0` retains the old tuple construction.
Plan diagnostics expose `prepared_tuple_layout`; scan metrics expose
`prepared_aggregate_tuples` and `reused_aggregate_group_keys`.

`REDIS_ROLLUP_INTERNED_KEYS` is also default-on. At most eight direct plain
integer, boolean, date, text or binary group columns can use independent exact
per-column dictionaries and a fixed eight-ID group key. NULL has its own entry,
CHAR padding follows existing equality, binary text is never truncated, and
prefix removal zeros only the IDs outside that level. No approximate hash is
used as identity. Original keys retain each group's first row and insertion
order. A dictionary has at most 65,536 entries. Capacity exhaustion or an
unexpected physical type reindexes accumulated groups using existing row keys
and retains the legacy path thereafter, without reevaluating aggregate inputs.
Unsupported types, aliases, collations or widths use existing keys throughout.
`rollup_interned_rows`, `rollup_interned_merges`, and `rollup_key_fallbacks` are
scan metrics; `0` retains existing keys.

The companion prepared rollup input evaluator has its own independent switch,
`REDIS_ROLLUP_PREPARED_INPUTS`, and `rollup_prepared_input_rows` metric. It
executes at the original accumulator position and is disabled for retained
execution. Its narrow typed arithmetic contract is covered by its own tests.

New optional native Bloom and build-semijoin receipts are diagnostics only:
`managed_join_bloom_checks`, `managed_join_bloom_rejections`, and
`managed_join_broad_semijoin_rows_pruned`. Missing, malformed, negative or
oversized optional fields are ignored for compatibility with old modules.
The build-semijoin count is a logical build-row count repeated by module partial
replies. Take its bounded maximum once per prepared handle; cache hits still
carry the logical count, rather than new physical pruning work.
