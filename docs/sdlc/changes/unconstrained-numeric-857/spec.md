# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Option

`adbc.redis.unconstrained_numeric` (`OptionStringUnconstrainedNumeric`), a
database and connection option.

- Value: a `NUMERIC(p,s)`, `NUMERIC(p)`, `DECIMAL(…)` or `DEC(…)` type name with
  an explicit precision, parsed with the type grammar of a `CAST` target (as
  `parseTypeText` parses it): precision 1 to 76, and the scales `CAST` accepts.
  Case and spacing are free.
  Bare `NUMERIC` and other types are `ADBC_STATUS_INVALID_ARGUMENT`.
- The empty string unsets it; unset is the default.
- `GetOption` returns `NUMERIC(p,s)`, or the empty string when unset.
- A connection takes the database's value when it opens; setting it on the
  connection changes only that connection, for statements executed afterwards.

## Contract

A result column is value-dependent when its planned type is unconstrained
`NUMERIC` (`ColType{Kind: KindDecimal, Precision: 0}`); see
[#824](../numeric-result-types-823-824/spec.md#824-executeschema-and-value-dependent-numeric).
With the option set to `T` = `NUMERIC(p,s)`, every top-level value-dependent
result column has type `T`:

| Result | Where it is applied |
|---|---|
| `SELECT` (materialized, streamed, empty, multi-parameter, retained partitions) | the top-level plan (`declareNumericResult`) |
| `ExecuteSchema` | the planned columns (`resultShape`), mapped as the plan is (`declareNumericColumns`), so the type is reported instead of `0A000` |
| live partitions (managed, snapshot, `live_hash`, unmanaged) | the partition plan, from the descriptor's recorded type |
| `INSERT`/`UPDATE`/`DELETE`/`MERGE … RETURNING` | the returned rows and columns (`fitResult`, `declareNumericRows`) |
| `GetTableSchema` of a table or view | each unconstrained `NUMERIC` column it lists |

Values convert as `CAST(x AS T)` converts them (`castValue`): rounding half
away from zero to scale `s`, NULL stays NULL, and a value with more than `p`
digits fails with SQLSTATE `22003` (`ADBC_STATUS_INVALID_DATA`), naming `T`.

**Plan rewrite.** For a non-set-operation `SELECT`, each value-dependent
output item's expression is wrapped in `Cast{T}` after planning, so every
execution path evaluates the cast that a hand-written `CAST` in the outermost
select list would. GROUP BY, ORDER BY and DISTINCT ON references to output
positions and names were resolved during planning, so they keep the exact
expression; `SELECT DISTINCT` compares the converted values. For a set
operation, the outermost node's column type is `T`; each branch's rows are
coerced to it as set operations already coerce them (`runSetOp`,
`unionRows.next`), so `UNION`, `INTERSECT` and `EXCEPT` compare converted
values and the returned rows are distinct as returned. Inner plans (derived
tables, CTEs, views, subqueries, set-operation branches) are not rewritten.

**Streaming.** A rewritten plan's columns have a fixed type, so
`unresolvedNumericResult` no longer keeps it from streaming; other streaming
conditions are unchanged. A `UNION ALL` tree streams only when its inner nodes'
types are fixed, as before (an inner node with a value-dependent column still
materializes).

**Partitions.** Managed, snapshot and `live_hash` descriptors (`partitionID`)
and unmanaged descriptors (`unmanagedPartitionID`) record the type as
`unconstrained_numeric` when it is set. `ReadPartition` plans with the
descriptor's type, not the reading connection's option, so every partition has
the schema `ExecutePartitions` returned. Managed descriptors with the field use
version 3. Drivers without this change reject such descriptors (their decoders
disallow unknown fields) instead of reading another schema. Retained
partitions run the statement with the option and store the converted output;
their descriptors are unchanged.

**Unchanged.** Without the option, everything. With it: columns of any other
type, explicit casts, nested fields, `CREATE TABLE … AS`, `INSERT … SELECT`,
`CREATE VIEW` and materialized views (which store or write values, not return
them), `GetObjects` and the SQL catalogs (`information_schema`, `pg_catalog`),
which describe SQL types, Substrait plans (whose decimals are explicit), and
`SHOW`.

## Alternatives

1. **Rewrite the SQL text or AST before planning.** Needs the types, which only
   planning knows, and would change what `GROUP BY 1` or an output alias
   refers to. Rejected.
2. **Convert values at each output path** (materialized rows, every stream
   reader, partition readers). Several independent sites, any one of which
   could be missed, and streaming eligibility would need its own exception.
   Rejected in favor of the single plan rewrite, which every path already
   evaluates.
3. **Also replace nested fallbacks.** Open question in the issue; deferred to
   the owner's decision (see [intent](intent.md#scope-and-exclusions)).

## Risks

- A cast around an expression can keep a Search, partitioned or server-reducer
  shortcut from recognizing it, exactly as a hand-written cast does; results
  stay correct, and integration tests compare the option with the hand-written
  cast.
- A mixed-version deployment cannot read partitions planned with the option on
  an older driver: the older decoder refuses the descriptor.
