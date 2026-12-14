# Intent

Requested 2026-12-02 (UTC) by the user ("work on those 2 also", meaning #755 and #756). Base: main `c0cddbae`. Issue: [#756](https://github.com/redis/redis-adbc-driver/issues/756). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Statement-only option.** `adbc.redis.execution_diagnostics_file` ([execution diagnostics](../../../execution-diagnostics.md)) was accepted only as a statement option.
- **Some clients can't reach it.** Clients that create their own statements and expose no statement options can't turn it on, notably DuckDB's `adbc_scanner` with an attached catalog. A database option was refused with "Unknown database option".
- **The effect.** The OLAP harness's `duckdb_adbc` route records why it has no diagnostics instead of measuring anything. DuckDB-route problems such as #627 lack a plan, worker grant, rows read and Redis time.

Outcome wanted, from #756:
- Accept the option at database and connection level, with statement values overriding them.
- Handle several statements running at once on one connection: either one file per execution in a directory, or a documented last-wins file.
- Document precedence and file naming. Cover them with a Go test, and show that a DuckDB `ATTACH … (TYPE adbc …)` run writes diagnostics.

Decision:
- **A directory, one file per execution.** At database and connection level the value names a directory. Each execution that sets no statement path writes `<start UTC>-<pid>-<sequence>.execution.json` there.
- **Why not last-wins.** One shared file would interleave the snapshots of executions that overlap, as the scanner's parallel scans do, so neither would be readable.
- **The statement value keeps its meaning.** It is still an exact file path, or `""` to turn diagnostics off for that statement.

Scope: driver options and documentation. The diagnostics format, its sampler and statement-level behavior are unchanged. Diagnostics for partitioned reads, which DuckDB `READ_ONLY` attachments and the harness's `duckdb_adbc` route use, are left to [#767](https://github.com/redis/redis-adbc-driver/issues/767).
