# Spec

2026-12-05 (base main `44424e9d`); see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Findings that shape the change

Measured on a TPC-H SF1 load with TAG key mirrors, Redis Software Flex with verified 4x QPF ([validation](validation.md)):
- **Q5's demand is not what was assumed.** On a mirrored load, Q5's `lineitem` demand is 46,008 `l_orderkey` keys, with the 2,003-key ASIA `l_suppkey` union in every batch. It is read as 6 batches of 8,192 keys in about 0.4 s, and Q5 takes about 7.1 s.
- **TAG unions are cheap.** Every TAG fact read of Q2, Q5, Q7, Q8 and Q9 took 1.1 s of wall time or less. Main's batches leave at most about 0.6 s to gain on any of them.
- **Sizing them like NUMERIC range unions loses** (#835's `flexUnionBatchSize`, about 48 batches). Its floor counts only the `|` operators in the rest of the query, which every batch repeats, and a NUMERIC range holds none:
  - Q8's `orders` demand repeats `@o_orderdate:[9131 9861]`, about 0.36 s of Search per batch. As 48 batches its read took 2.9 s instead of 0.8 s.
  - The rule was 0.1-0.2 s slower for Q5's, Q7's and Q8's `lineitem` reads.
- **Reads with fewer batches than Search workers gain from one per worker, read alone.** Q7's 12,008-customer `orders` demand is under 16,384 keys, so main reads it as one query (0.90-0.96 s). As 6 batches it took 0.35 s. Q9's 10,664 parts went from 1.05-1.07 s as the 4 batches the result limit needs to 0.91 s as 6. Q8's 29,952 customers went from 0.79-0.83 s as 4 batches to 0.72-0.74 s as 6.
- **Under the harness, Q9 lost.** With all three cut into 6 batches, Q7 took 0.6 s less, Q8 0.2 s less and Q3 0.3 s less, but Q9 took 0.5-0.7 s longer in two ABBA passes, although its `lineitem` read alone was faster. Q9's is the only read over the result limit that the rule changed. Why it lost was not isolated; the rule keeps main's batches over the limit.
- **Reads that already have at least 6 batches don't gain.** Q5's (6 batches), Q7's (15) and Q8's (12) `lineitem` reads were within about 0.1 s of main with 6, 12 or 24 even batches, no count consistently faster, and slower with 48.

## Contract

**TAG key mirror union batches within Search's result limit** (`flexTagUnionParts`, `go/flex_union_batches.go`). A TAG key mirror union of n distinct keys, in a read of at most the result limit's rows (`flexUnionBatches`), is read as follows:
- **Unchanged:** when ceil(n / 8,192) is at least `flexUnionWorkers` (6), batches hold `flexTagUnionBatchTerms` (8,192) keys in key order, the last holding the rest, as on main.
- **One batch per worker:** otherwise the union is cut into `max(ceil(n / 8,192), min(6, floor(n / flexTagUnionMinBatchTerms)))` even batches in key order. `flexTagUnionMinBatchTerms` is 1,024. Batch sizes differ by at most one and never exceed 8,192.
- **One query:** a union that this reads as a single batch, so fewer than 2,048 keys, is not split. Main split TAG unions within the limit only from 16,384 keys.

**Over the result limit** (`flexUnionBatchesFor`), TAG unions keep main's batches: `min(8,192, ceil(n / the batches the limit needs))` keys each, the last holding the rest. These can hold more keys than the same union's batches within the limit. So `snapshotQueryFits`, which checks the batches within the limit against 1 MiB, now also checks the widest run of that many consecutive keys, with the rest of the query, for the fewest batches a read over the limit has (3 at the default limit).

**Unchanged:**
- Which queries split (`flexUnionSplit`, `flexUnionSplittable`) and batch exactness: a row has one tag, so it matches one key and one batch.
- NUMERIC range unions (`flexUnionBatchSize`, `flexUnionEven`).
- Six batches read at a time, in key order, with each batch's index proofs, LIMIT, merged counts, warnings and refusals (`completeSnapshotSearch`).
- Budgets, demand limits, the keyed semi-join's batches, the 1 MiB / 8 MiB size gate, and every non-Flex path.

## Where it applies

Every complete Flex candidate read, within Search's result limit, of a TAG key mirror union; reads over the limit keep main's batches. A TAG key mirror union is a key demand on an integer column of an index created at or after #834. On the measured TPC-H SF1 load:

| Read | Keys | Rest of the query | Main | This change |
|---|---:|---|---|---|
| Q7 `orders`, FRANCE and GERMANY customers | 12,008 | none | one query | 6 × 2,001-2,002 |
| Q8 `orders`, AMERICA customers | 29,952 | `@o_orderdate` range | 4 × 8,192 (last 5,376) | 6 × 4,992 |
| Q3 `orders`, BUILDING customers | 30,142 | `@o_orderdate` range | 4 × 8,192 (last 5,566) | 6 × 5,023-5,024 |
| Q3 `lineitem`, BUILDING customers' orders (over the limit) | 147,126 | `l_shipdate` range | 18 × 8,192 (last 7,862) | unchanged |
| Q9 `lineitem`, green parts (over the limit) | 10,664 | none | 4 × 2,666 | unchanged |
| Q5 `lineitem`, ASIA customers' 1994 orders (over the limit) | 46,008 | 2,003 ASIA suppliers | 6 × 8,192 (last 5,048) | unchanged |
| Q7 `lineitem`, FRANCE and GERMANY orders (over the limit) | 121,324 | `l_shipdate` range, 798 suppliers | 15 × 8,192 (last 6,636) | unchanged |
| Q8 `lineitem`, AMERICA orders (over the limit) | 91,179 | 1,451 parts | 12 × 8,192 (last 1,067) | unchanged |
| Q2 `partsupp`, EUROPE suppliers | 1,987 | 747 parts | one query | unchanged |

Unmirrored indexes, such as those loaded before #834, keep NUMERIC unions, and with them #835's sizes.

## Tests

- **No Redis:**
  - `TestFlexTagUnionPartsMeasuredShapes` (new): the table above as batch sizes, with each key once and in order, plus Q9's parts within the limit (6 batches), the 2,047/2,048-key boundary and a 60,000-key union that keeps its 8 batches of 8,192 within the limit. It fails with main's batching: the first failing case is the 2,048-key union, which main reads as one query. It also fails with the first version of this change (`6adbe109`), which cut Q9's over-limit read into 6.
  - `TestFlexTagUnionBatches`: 7 keys at 3 per batch (lowered) make 3 even batches. Over the limit, main's 4 batches of at most 2. Duplicate keys still count once.
  - `TestFlexKeyDemandUsesTagMirror`: the 16,484-key demand is read as 6 even batches, not 3.
  - `TestSnapshotQueryFits`: the oversized-batch case now builds a union of distinct keys over 2 MiB, with the floor raised so it splits into 2 batches of over 1 MiB each, which are refused. With the defaults, the same union fits. A new case puts 12,000 keys beside about 1 MiB - 24 KiB of other conjuncts: its 6 batches of 2,000 within the limit fit, but over the limit its 3 batches of 4,000 would not, and it is refused.
  - Unchanged and passing: `TestFlexUnionBatchesSplitsOnlyExactKeyUnions`, `TestFlexUnionBatchesForSplitsOverResultLimit`, `TestCompleteSnapshotSearchBatchesMatchOneQuery`, `TestFlexKeyedChunkKeysIsTheMeasuredBatch`.
- **Flex integration:** `TestSQLFlexTagKeyMirror` lowers `flexTagUnionBatchTerms` to 50. Its demand of 670 keys is then 14 batches, more than one per worker, so they hold 50 keys each as on main. `TestSQLFlexSnowflakeFactPrefetch`'s 1,000-key TAG union stays one query.

## Not covered

- **SSB and TPC-DS** were not measured with mirrors. The rule changes only unions of 2,048 to 40,960 keys, in reads within the result limit.
- **Why Q9 lost** with 6 over-limit batches was not isolated. Other over-limit reads, such as a larger fact's, were not measured with the rule.
- **Unmirrored and rewritten indexes:** this load had no #809 rewrite. TAG unions there cost per matched row is not known.
- **Concurrency:** batches compete with the query's other Search reads, such as the fact prefetch (#825). The probes read each demand alone; the harness runs show the whole query.
- **Search cost per key** is not modeled; the minimum batch is a fixed 1,024 keys.
