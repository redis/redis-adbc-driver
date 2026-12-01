# Intent

Requested 2026-12-01 (UTC) by the user. The question was "Fix the gate probe from #762 here?", and the answer was "Yes, fix it". Base: main `f6dc832b`. Issue: [#762](https://github.com/redis/redis-adbc-driver/issues/762). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Background:
- **The failure.** On 2026-12-01 the local Redis Software Flex fixture with TPC-DS SF1 and SF 0.1 restarted and reloaded from its own AOF base. The Search indexes were rebuilt from the keyspace. Both profiles then passed `run.py tpcds --load-only --reuse-loaded`'s count check. But the [Flex compaction gate](../flex-ssb-compacted/spec.md#harness-gate) waited the full 900 s and refused with `promotion: exemption point-term FT.PROFILE failed (IndexError); item: ... (IndexError)`.
- **The cause.** The small-index exemption's probe read its point-term value through `FT.SEARCH ... RETURN`. On that server, Search content loading had lost documents. `RETURN` pages dropped most of them and `total_results` shrank to match, while `NOCONTENT` pages kept every one. On the 300-document `promotion` index, `RETURN` with `LIMIT 0 1` gave an empty page with `total_results` 299.
- **Three problems in the gate.** The refusal named only an exception class. It waited for a state that waiting does not fix. And its evidence depended on a Search feature that the driver's Flex reads do not use: they search with `NOCONTENT` and read row HASHes.
- **A fresh load into a recreated database returned every document,** and the gate passed. The upstream Search behavior is reported outside this repository.

Outcome wanted, from #762:
1. Take the probe value from the row HASH, not from Search content loading.
2. Check content loading explicitly. When `RETURN` drops documents, refuse at once with a named problem, instead of an `IndexError` after 900 s.
3. Record each probe failure's exception message, not only its class.
4. Cover the case with a unit test built from the observed replies.

Decision: the content-loading comparison runs on exempt indexes only (at most 10,000 documents), not on every mapped index as #762 suggested. The per-query recheck runs it again before each timed query. A `*` page over a large index counts every match, which took over 5 s on the 11,745,000-document `inventory` index, and reads index data right before timing. The 2026-12-01 loss affected every index, so on a restarted fixture the exempt small indexes, whose GC history the restart reset, detect it.

Scope:
- Harness and documentation only. There is no driver change.
- Flex only, and only profiles that opt into the exemption. The strict default gate reads no document content and is unchanged.
