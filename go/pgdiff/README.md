# PostgreSQL 18 SQL dialect comparison through ADBC

The target is PostgreSQL 18 SQL dialect compatibility through ADBC, tracked in
[#118](https://github.com/redis/redis-adbc-driver/issues/118). This curated
comparison does not establish complete PostgreSQL compatibility or SQL:2023
Core conformance. Passing the full upstream regression suite would also need
its configuration and exclusions stated; it is not a standards certification.

Use the disposable Software fixture and re-enter its effective QPF/policy gate
for the comparison:

```sh
make -C go redis-up
cd go
bash software-setup.sh --exec make pgdiff
make pgdiff-test
```

The default test target is Redis Software with active, verified 4x QPF. The
setup checks the exact database before exporting its connection settings.

Requires Docker and uv. The target builds the current driver, starts ephemeral
PostgreSQL **18.6**, pinned by its linux/amd64 manifest digest, and removes it on
exit. The reference uses UTF-8, `--locale=C`, UTC, ISO MDY dates and Postgres
interval display. Redis returns Arrow intervals directly. Every corpus file gets
a fresh `pgdiff_<uuid>` schema and fresh connections; transactions on every named
connection are rolled back before schema cleanup. Closing those connections also
cleans up temporary tables. No database-wide flush is used. Use a test database:
driver connections can recover abandoned driver operations.

## Redis Software RAM versus Flex

Run the same SQL and parameters against two disposable Redis Software databases
using the current driver. Both fixture scripts verify active 4× QPF before they
write the connection settings. The example gives Flex 4 GiB RAM for Search.

```sh
make -C go redis-up
cd go
FLEX_DB_PORT=12001 FLEX_SHARDS=3 FLEX_MEMORY_MB=16384 FLEX_RAM_MB=4096 bash flex-setup.sh
source build/test.env
export REDIS_RAM_URI="$REDIS_URI" REDIS_RAM_CA_FILE="$SSL_CERT_FILE"
source build/flex-test.env
export REDIS_FLEX_CA_FILE="$SSL_CERT_FILE"
make flexdiff
```

For existing verified fixtures, export `REDIS_RAM_URI`, `REDIS_FLEX_URI`,
`REDIS_RAM_CA_FILE`, and `REDIS_FLEX_CA_FILE`. The driver must autodetect
the expected mode on each TLS endpoint. Use test databases and trusted corpus
files. The runner executes setup and mutations, including native Search index
creation for application-owned fixtures.

Add JSON cases under [flex-corpus/](flex-corpus/). Each file gets an isolated
schema and paired connections. Use `{{schema}}` for SQL identifiers and native
fixture key prefixes. Setup statements run before the cases, and multi-step cases
can pair a mutation with its readback. Use `"update": true` to compare affected
row counts and `"params"` for positional `$n` bindings. To exercise live tables,
set `"live": true` and qualify them with `redis_live`. The generated fixture
schema itself is managed. In cleanup, delete live fixture rows before dropping
their tables. The unmanaged corpus demonstrates seeding HASHes and a filtered
Search index without going through the driver.

Comparison includes Arrow field names, types and nullability, row values and
duplicate counts, affected rows, SQLSTATE and ADBC status. A top-level
`ORDER BY` compares the returned sequence. Give ordered cases a total order,
or set `"ordered": false` if relative ordering is immaterial. Identical errors
are parity matches, and the report records them as errors on both backends.
The two lanes run in parallel.

```sh
make flexdiff FLEXDIFF_ARGS='--filter unmanaged-key-lists --report build/flexdiff-keys.json'
```

For a broad sweep, reuse the entire checked-in pgdiff SQL corpus and compare
the current build with a Git ref in one invocation. Run from the repository
root after exporting the fixture endpoints.

```sh
make -C go flexdiff FLEXDIFF_ARGS='--include-pgdiff --baseline-ref origin/main'
```

The reference build is temporary, and the two builds run against the same
fixtures with fresh SQL and Search objects. Use `--baseline-driver PATH` to
reuse an existing library. Omit `--include-pgdiff` for the focused suite. The
broader sweep uses the pgdiff SQL, setup and named connections against RAM
and Flex. PostgreSQL-specific expectations and allowlists are excluded. An
error shared by both backends is a parity match.

Use a `probe_matrix` in a focused corpus to combine named `queries` and
`predicates`. Each query supplies a `{{predicate}}` slot, and the generated
case IDs combine the query and predicate names. This lets row and aggregate
queries share the same filter variants and fixture.

The default JSON report is `go/build/flexdiff-report.json`. A baseline run also
writes a sibling `flexdiff-report-baseline.json`, and the candidate report
lists fixed cases, regressions, remaining differences and changed RAM results.
A case counts as fixed when RAM's outcome is unchanged and Flex now matches
it. A run exits 0 when the candidate matches RAM and any baseline RAM outcomes,
1 for differences, or 2 for infrastructure or invocation errors. Fixture
errors indicate gaps in what the run could compare. Coverage depends on the
statements, fixtures and Redis Software configuration used.

See the [first run and fixes](../../docs/sdlc/changes/flex-differential-runner/validation.md).

## PostgreSQL 18 baseline (2026-11-09)

Against PostgreSQL 18.6 (C collation), Redis Software / Redis 8.8.0, three shards,
verified active 4x QPF, and driver base `08d75d50888374b805a5c89f5bb94a46cf6fe8a9`
plus the working-tree reference upgrade: **452/651 scored cases passed (69.4%)**,
**199 mismatches**, two allowed extensions, two explicit scope exclusions, and
zero infrastructure errors (655 total cases). SQL implementation was unchanged.
This is a measured baseline of the curated corpus, not a passing compatibility
suite or the full PostgreSQL 18 regression suite. See
[validation and aggregate evidence](../../docs/sdlc/changes/postgresql18-target/validation.md).

## PostgreSQL 18 mismatch triage (2026-11-10)

At implementation revision `b35a4739`, on the same Software/4x QPF configuration,
**574/651 scored cases pass (88.2%)**, with **77 failures**, two allowed
extensions, two explicit scope exclusions and zero infrastructure errors.
Of the 188 baseline failures in #359, 122 now pass and 66 remain explicitly
deferred; the original eleven cases in #360 account for the other failures.
No previously passing case regressed. See the [case audit and validation](../../docs/sdlc/changes/postgresql18-359/validation.md).

```sh
# Nonzero while any retained case has not passed:
python3 go/pgdiff/check_issue359.py go/build/pgdiff-report.json
# Triage coverage only; deferred failures still fail the comparison:
python3 go/pgdiff/check_issue359.py go/build/pgdiff-report.json --triage
```

Run these commands from the repository root. `--triage` is an accounting check;
it does not establish compatibility or modify the runner's result/allowlist.

## PostgreSQL 18 join/whole-row follow-up (2026-11-10)

The [#361 follow-up](../../docs/sdlc/changes/postgresql18-361/validation.md)
measured **589/651 scored passes (90.48%)**, **62 failures**, two allowed
extensions, two explicit exclusions and zero infrastructure errors on Redis
Software / Redis 8.8.0 with active, verified 4x QPF. The source-content manifest
records the tested working tree. All fourteen targeted join/whole-row cases
pass, as does an existing `row_to_json` case; five #361 cases remain unresolved.
The corpus and allowlist are unchanged. This is a curated pass rate, not a
measurement of complete PostgreSQL functionality or a passing full suite.

Anonymous composites compare ordered field values and physical field types,
using PostgreSQL binary field OIDs independently of Arrow. Struct children are
read by position, preserving duplicate names and NULL-record versus all-NULL-field
semantics. PostgreSQL reference results now use binary decoding; exact temporal
range/fraction and catalog display-name conversions have dedicated checks.
Field names are covered by SQL/Arrow regression tests, rather than inferred
from anonymous-record wire metadata, which carries field OIDs but no names.

## PostgreSQL 18 JSON follow-up (2026-11-10)

The [#98 JSON batch](../../docs/sdlc/changes/postgresql18-json/validation.md)
measured **597/651 scored passes (91.71%)**, **54 failures**, two allowed
extensions, two explicit exclusions and zero infrastructure errors on Redis
Software / Redis 8.8.0 with verified active 4x QPF. All 589 previous passes are
preserved. The eight remaining JSON corpus cases pass; the broader #98 wishlist
remains open. A separate 39-case adversarial comparison is outside the scored
corpus and does not change its denominator. Corpus SQL and allowlists are unchanged.

## PostgreSQL 18 recursive LIMIT follow-up (2026-11-10)

The [#361 recursive LIMIT batch](../../docs/sdlc/changes/postgresql18-recursive-limit/validation.md)
measured **599/651 scored passes (92.01%)**, **52 failures**, two allowed
extensions, two explicit exclusions and zero infrastructure errors on Redis
Software / Redis 8.8.0 with verified active 4x QPF. Both targeted cases pass;
all 597 previous passes remain passing. A separate 20-case comparison checks
boundaries without changing the scored denominator. Single-row progressions
with a sole direct LIMIT consumer can stop early; other consumers retain full
evaluation. Corpus SQL and allowlists are unchanged. Three #361 cases remain.

## PostgreSQL 18 final query-gap follow-up (2026-11-10)

The [final #361 corpus batch](../../docs/sdlc/changes/postgresql18-final-query-gaps/validation.md)
measured **602/651 scored passes (92.47%)**, **49 failures**, two allowed
extensions, two explicit exclusions and zero infrastructure errors on Redis
Software / Redis 8.8.0 with verified active 4x QPF. The three targeted CASE,
EXTRACT/window and dbt text-metadata cases pass, preserving all 599 prior passes.
All nineteen #361 corpus cases now pass; the implementation remains scoped and
is not the complete PostgreSQL optimizer or general recursive streaming.
Thirty-four separate edge cases pass outside the scored denominator. Corpus SQL
and allowlists are unchanged.

## Context and peer comparison follow-up (2026-11-17)

The [#364 follow-up](../../docs/sdlc/changes/pgdiff-context-364/validation.md)
measured **605/645 dialect passes (93.80%)**, **40 failures**, five verified
endpoint-context cases, one verified interval-syntax extension, two existing
allowed extensions, two exclusions and zero infrastructure errors (655 total).
The denominator changed because the five identities and one extension are now
reported separately; this is not six newly implemented dialect cases.

`comparison_policies.py` binds all seven policies to exact file/case/SQL. It
checks endpoint usernames and versions independently, including the reference
connection's startup version and the driver's PostgreSQL 18 compatibility
advertisement (`18.0` / `180000`). Raw reference and driver identities remain
in the private report. PostgreSQL's full build text stays distinct from the
Redis driver identity. The advertised dialect target does not assert full
PostgreSQL compatibility or Core conformance.

The single window case compares multisets only within adjacent equal-rank
peer groups, preserving ordering between distinct ranks, duplicates, types and
every field value. Other ordered cases remain strictly ordered. The exact
unquoted-INTERVAL case requires PostgreSQL 42601 and the independently checked
Redis UTC timestamp result; it is an `extension`, never a dialect pass.
Corpus SQL, provenance, oracle and allowlist are unchanged. The #359 audit
revalidates these explicit dispositions without treating them as dialect passes.

## Finite numeric GCD/LCM follow-up (2026-11-17)

The [finite decimal subset](../../docs/sdlc/changes/numeric-gcd-lcm/validation.md)
adds exact fractional GCD/LCM with decimal256 output, preserving maximum input
scale and rejecting results beyond 76 digits with 22003. A separate retained
regression corpus reports 67 passes and one explicit Arrow-range exclusion,
without changing the curated corpus denominator. Its final full comparison
retains the 605/645 dialect passes and forty failures above. Broader overload
resolution remains tracked in #475 and the wider function surface in #110.

## GCD/LCM overload resolution follow-up (2026-11-17)

The [#475 correction](../../docs/sdlc/changes/gcd-lcm-overloads-475/validation.md)
resolves integer/bigint/numeric candidates before NULL short circuit or row
reads. A separate generated 426-case type/literal matrix records 425 matches
and one documented decimal-range exclusion, with zero unexpected failures.
It includes empty inputs, wrappers, DEFAULTs and overflow controls. Generate it
with `python3 go/pgdiff/gcd_lcm_overloads.py /private/test-output`, then use that
directory with `--corpus`. The curated corpus still records 605/645 dialect
passes and forty failures; this follow-up does not change its denominator.

## Historical PostgreSQL 16 baseline

The results below are historical PostgreSQL 16 comparisons. The retained
regression inputs and SQLSTATE oracle remain sourced from REL_16_15; their
provenance is deliberately unchanged. The runner compares those inputs against
the live PostgreSQL 18 reference. A PostgreSQL 18 source-corpus import and broader
coverage remain separate work; this is not the PostgreSQL 18 regression suite.

Measured October 9, 2026 against Redis OSS 8.6.2 and the driver from main
`f0cf7e9`, with the pinned Postgres reference:

| Tier | Passed / scored | Pass rate |
|---|---:|---:|
| Compatibility issues | 62 / 191 | 32.5% |
| Postgres regression subset | 229 / 371 | 61.7% |
| Captured dbt SQL | 19 / 23 | 82.6% |
| Smoke cases | 13 / 13 | 100% |
| Additional type checks | 4 / 5 | 80% |
| **Total** | **327 / 603** | **54.2%** |

There are **607 cases** in total: the four unscored cases are two exactly
allowlisted extensions (`TIMESTAMP(9)`, `TRY_CAST`) and two explicit scope
exclusions (XML, DO/PL/pgSQL). No fixture or infrastructure errors occurred.
This measures the checked-in curated corpus, not full Postgres conformance.
Unresolved SQL compatibility failures remain visible in the report and belong
to the language issues under #274.

## Coverage and provenance

- [issue-coverage.json](issue-coverage.json) inventories #274's issue repro
  tables, including #187/#188. The SQL rows are covered with stable case IDs;
  parameterized LIMIT/OFFSET, quoted identifiers, metadata, constraint failures,
  rollback/savepoints, visibility and two-connection SKIP LOCKED have explicit
  fixtures. Client/tool integration issues #273/#275–#280 and the DB-API connect
  warning in #269 are recorded as outside the SQL corpus. Crash recovery and
  concurrent atomicity stress tests remain outside this deterministic runner.
- [postgres-coverage.json](postgres-coverage.json) records selected statement
  IDs and inclusive omitted-statement ranges with reasons, for all 17 requested
  regression areas. The original files from **REL_16_15**, commit
  `7d3e000c5961a544302072058a1184e9a588837b`, source URLs, SHA-256 checksums and
  PostgreSQL license are retained in `upstream/postgres`. These are independent
  subsets with reduced fixtures, not the full upstream regression database.
  External psql/COPY datasets, volatile queries, procedural features and later
  queries requiring more fixtures have explicit omission reasons.
- [dbt-coverage.json](dbt-coverage.json) maps the corpus back to captured SQLQuery
  events. Three passing functional tests ran against the pinned reference:
  upstream `BaseSimpleMaterializations.test_base`, `BaseIncremental.test_incremental`
  and the supplied dbt_utils fixture. `dbt-core`, `dbt-postgres` and
  `dbt-tests-adapter` were **1.9.1**; dbt_utils was **1.3.0**, commit
  `e164c645238ca98f21b2ecc558912b94b3d75a9f`. The 217 SQL events, seed CSVs,
  version manifest and licenses are in `upstream/dbt`. The importer chooses
  materializations, incremental writes, metadata, a join-based comparison,
  surrogate keys, safe division and union_relations. It removes catalog
  qualifiers, substitutes the isolated schema and stabilizes temporary suffixes;
  these adaptations are recorded, including source-string changes in
  union_relations. No credentials or external data are needed to replay them.

Rebuild the checked-in derived corpora offline from their pinned sources:

```sh
uv run --project pgdiff python pgdiff/import_postgres.py
uv run --project pgdiff python pgdiff/import_dbt.py
```

Postgres SQLSTATE expectations are recorded in `upstream/postgres/oracle.json`
from the pinned reference with these exact reduced fixtures. Their SQL hashes
are checked during import. They describe both successful queries and intentional
upstream error tests; they don't approve a Redis mismatch. Changing a fixture or
query requires reviewing its reference expectation.

To recapture dbt events, from the repository root (network required only for
capture dependencies and the pinned dbt_utils source):

```sh
uv run --no-project --python 3.12 \
  --with dbt-postgres==1.9.1 --with dbt-core==1.9.1 \
  --with dbt-tests-adapter==1.9.1 --with pytest --with 'psycopg[binary]' \
  --with adbc-driver-manager --with pyarrow --with sqlparse \
  python go/pgdiff/capture_dbt.py
```

Capture logs can interleave across threads. Reimport and review the resulting
case IDs/source hashes after recapture; normal test runs use the committed corpus.

## Fixtures and comparison

Each JSON file declares `area`, `tier`, optional source/provenance, `setup`
(single SQL statements), and `cases` with stable IDs. Cases run sequentially,
so mutations remain visible within the file. Independent mutation scenarios
belong in separate files. A failed setup marks `fixture-error`, blocks that file,
and doesn't enter the compatibility pass-rate denominator.

A simple case contains `sql`. Optional `params` use canonical `$1`, `$2`, etc.:
only placeholder tokens are translated to psycopg `%s` or ADBC `?`; literals and
comments are preserved, and repeated parameters keep their values. A scenario
contains `steps`, each with SQL and an optional named `connection`; each name
gets a separate paired connection to the same schema. Every step's outcomes are
retained, and any failing step makes the scenario fail. This measures transactions
and locks rather than faking their behavior through autocommit.

`{{schema}}` and `{{catalog}}` are controlled environment substitutions. Optional
`context_values` maps a column index to exact expected Postgres/Redis values,
for example `{"0":{"postgres":"postgres","redis":"redis"}}`. Only those
correct values compare as equivalent; arbitrary catalog values don't disappear.
Raw outcomes stay unchanged in the report. `expect_postgres` declares the
expected SQLSTATE, or null for success; a changed reference outcome is a fixture
error rather than a dialect score.

Rows compare as multisets, preserving duplicates, unless an outer `ORDER BY`
constrains output order. Subquery, window and aggregate ordering don't order the
result. `ordered: true/false` can override detection. Use total outer ordering
when ties matter. One source-bound window policy compares only equal-rank peers;
the other adapted window case retains its documented empno tie-breaker. Avoid
unordered LIMIT samples except explicitly deterministic recursive generators.
The script scanner handles PostgreSQL E/dollar quoting, nested comments and psql
commands without discarding intentionally invalid Unicode/error-test literals.

Errors compare SQLSTATE; missing SQLSTATE never counts as a pass. Transport
errors are infrastructure failures. Arrow decoding failures are reported as
compatibility differences, without aborting the rest of the corpus. Floats
compare exactly (including signed zero/NaN), with no tolerance. Decimals retain
all digits but ignore trailing fractional zeros. JSON text compares as returned.
Nanosecond timestamps retain all digits without requiring pandas.

## Type comparisons and limits

Physical comparisons include integer/float widths, bool, binary, string, date,
time, timestamps with/without zone, decimal and interval. The report retains
Postgres OIDs/typmods and Arrow type details. A case may opt into extra checks,
e.g. `"type_checks":{"0":["precision","scale"]}` for a declared numeric column,
or `"type_checks":{"0":["unit"]}` for a timestamp.

Declared numeric precision/scale are decoded from typmods. Temporal typmods are
mapped to the corresponding Arrow unit (1–3 fractional digits use ms; 4–6 use us),
with declared precision also retained. Checks must use fixtures with sufficient
metadata: arbitrary-precision expression results often have no numeric typmod.
Arrow cannot identify a declared timestamp precision within one storage unit.
High-precision TIME and BC/out-of-Python-range Arrow date/timestamp values still
have representation limits; conversion errors stay visible.

Postgres text/varchar/bpchar/name, JSON/JSONB and timetz map to physical Arrow
strings. Native JSON fields additionally carry canonical `arrow.json` extension
metadata and a SQL type marker; the comparator unwraps storage without altering
JSON text. Arrow result metadata alone cannot prove those semantic identities.
The type corpus therefore also queries information_schema names and exercises
JSON/JSONB and timetz values; it does not claim native JSON storage is equivalent
to VARCHAR. Unmapped arrays/composites/user-defined result types retain their
Postgres OIDs and are not silently equated to unrelated Arrow types.

## Exceptions, reports and CI

`allowlist.json` maps `relative/file.json:case-id` to reason, issue and exact
normalized Postgres/Redis outcomes. Only those snapshots are allowed; changed
outcomes fail and a fixed case passes. Unresolved compatibility bugs aren't
allowlisted. An explicit `unsupported` declaration requires a documented scope
reason plus an expected SQLSTATE, or the complete exact Redis error when its
SQLSTATE is missing. A changed message/state then fails; missing functions or
parser errors aren't generally excluded.

The runner prints counts/rates by file, area and tier, plus every unexpected
difference. `build/pgdiff-report.json` includes both outcomes, step results,
provenance, grouped summaries and infrastructure errors. Allowed, unsupported,
blocked and fixture errors are separate from `pass / (pass + fail)`.

Exit codes: **0** all scored cases match; **1** compatibility differences;
**2** fixture, startup, transport or cleanup failures. The manual
[pgdiff workflow](../../.github/workflows/pgdiff.yml) publishes the JSON and
console artifacts, reports dialect gaps without failing the job, and fails for
fixture/infrastructure problems. CI is optional and doesn't run on every PR.

```sh
make pgdiff PGDIFF_ARGS='--corpus /path/to/corpus --report build/other-report.json'
```

## DEFAULT definition/use comparison (#479)

Generate the independent lifecycle corpus outside the curated sources:

```sh
python3 go/pgdiff/default_timing.py /private/default-corpus
```

Pass it to pgdiff with `--corpus`. The 52 scenarios contain 170 ordered steps,
with exact expected PostgreSQL error phases/SQLSTATEs, later row checks and
metadata checks. They cover deferred CREATE/SET/retained TYPE defaults,
assignment versus explicit casts, UUID/array/JSON identity, interval inputs,
typed NULLs, typmods, empty SQL sources, MERGE, volatile effects and sequence
consumption. No curated SQL, expected result or allowlist changes.
[Verification and review](../../docs/sdlc/changes/default-timing-479/validation.md)
record the additional native binding/race coverage and separate remaining
retained-literal ALTER TYPE defect (#484).

## Unicode function comparison (#110)

Generate an independent corpus outside the curated source tree:

```sh
python3 go/pgdiff/unicode_functions.py /private/unicode-corpus
```

Pass that directory to pgdiff with `--corpus`. The 404-case matrix covers all
four normalization forms, PostgreSQL 18's Unicode 16 behavior (including the
35 normalization-relevant Unicode 17 additions), long combining sequences,
escapes/surrogate pairs, strict NULLs, signatures/argument counts, lazy branches,
empty input and parser distinctions. It changes no curated SQL, expected results
or allowlist. [Verification and Unicode source provenance](../../docs/sdlc/changes/unicode-functions-110/validation.md)
also record the full Unicode 16 conformance-vector run. General DEFAULT value
error timing is a separate known issue, [#479](https://github.com/redis/redis-adbc-driver/issues/479).

## Normalization predicate comparison (#110)

`python3 go/pgdiff/is_normalized.py /private/normalized-corpus` creates an
independent 453-case corpus for `IS [NOT] [form] NORMALIZED` and
`is_normalized(text [, form_text])`. Compare it with pgdiff's `--corpus` option.
It covers all four forms, strict NULLs, typed arguments, empty relations,
operator precedence, lazy expressions, fixed CHAR, long combining sequences
and Unicode16/17 boundaries. No curated SQL, comparison policy or allowlist is
changed. [Validation and scope](../../docs/sdlc/changes/is-normalized-110/validation.md)
retain the separately discovered generic DEFAULT grammar issue #481.

## FACTORIAL comparison (#110)

`python3 go/pgdiff/factorial.py /private/factorial-corpus` creates a separate
130-case corpus for `--corpus`: all exact values 0!..56!, integer widening,
unknown literals, NULLs/signatures, argument counts, empty/lazy planning and
PostgreSQL overflow. Four 57!/100! comparisons (ordinary and empty queries)
explicitly verify the existing Arrow decimal256 precision76 rejection while
PostgreSQL can represent the value. These are unsupported range cases, not
passes. The curated SQL/oracles/allowlist remain unchanged. See
[verification and range scope](../../docs/sdlc/changes/factorial-110/validation.md).

## Seeded random functions (#110)

`python3 go/pgdiff/random_functions.py /private/random-corpus` generates a
separate stateful matrix for `SETSEED`, `RANDOM_NORMAL` and existing `RANDOM()`.
Pass that directory to `--corpus`. Uniform doubles compare exact binary values;
normal results are explicitly rounded to nine fractional digits in the SQL,
because Go math and the PostgreSQL server's C library can differ by a few ULP.
No global float tolerance, oracle expectations or allowlist are changed.
The matrix covers seeds, interleaving, reseeding/session isolation, named
arguments, strict NULLs, signatures, empty input and logical void results.
See [validation and source provenance](../../docs/sdlc/changes/random-functions-110/validation.md).

The matrix also retains the selected-volatile CASE planning regression as three
ordinary cases. Before the shared CASE purity correction (coordinated with
[#479](https://github.com/redis/redis-adbc-driver/issues/479)), the CASE and its
continuation failed (214/216 overall). With the correction, all 216 cases pass;
none was excluded or relabeled. DEFAULT definition-time evaluation remains
tracked separately in #479.
