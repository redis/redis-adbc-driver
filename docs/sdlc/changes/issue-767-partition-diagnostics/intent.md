# Intent

Requested 2026-12-02 (UTC) by the user ("Yes, start #767"). Base: #768's head `560643ff`, which makes `adbc.redis.execution_diagnostics_file` a database and connection option. Issue: [#767](https://github.com/redis/redis-adbc-driver/issues/767). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **No diagnostics for partitioned reads.** Only the SQL execution path started execution diagnostics. `ExecutePartitions` (partition planning) and `ReadPartition` (each partition's stream) recorded none, whatever the option's level.
- **That's DuckDB's main route.** DuckDB's `adbc_scanner` reads `READ_ONLY` attachments through those partitioned reads, so neither those attachments nor the OLAP harness's `duckdb_adbc` route recorded diagnostics. On 2026-12-02, with #768's driver, a `READ_ONLY` attachment wrote no files while a read-write one wrote three.
- **The consequence.** DuckDB-route problems such as #627 lack a plan, rows read and Redis time per partition.

Outcome wanted, from #767:
- Planning records one execution.
- Each `ReadPartition` records its own, in the connection's diagnostics directory, sampled until the reader ends rather than until `ReadPartition` returns, so its counters cover the whole partition.
- Reader cleanup, cancellation, Arrow ownership and worker-token release stay unchanged.

Decisions:
- **Finish from the transport, not the readers.** The final status is written from the execution transport's finish, which each partition reader's own close path already calls (see `executionTransport.reader`). The reader close code changes by one argument: `finishWith(r.err)` instead of `finish()`.
- **Why it must be synchronous.** A first attempt that waited on the transport's `done` in a goroutine wrote the final status after `Release` returned, so a caller reading right afterwards could still see `running`. The hook therefore runs synchronously inside finish, before `done` closes.
- **Why the reader's error is passed in.** The readers call finish while holding their lock, and their `Err()` takes that lock, so a synchronous hook must not call the reader.
- **Statuses.** `stream_closed` (ended, released, or closed early) and `stream_failed` (closed with an error). A read that fails before returning a reader records `execute_failed`.

Scope:
- Driver and documentation.
- Using the directory from the harness's `duckdb_adbc` route is a harness follow-up.
