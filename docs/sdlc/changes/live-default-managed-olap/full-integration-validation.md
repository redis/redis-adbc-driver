# Full SQL and Python integration follow-up

Date: 2026-12-16. PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174).
Tested base: `9836745f`, plus the follow-up changes in this PR.
See [intent](intent.md), [contract](spec.md), and [plan](plan.md).

## Scope and environment

Run the complete `^TestSQL` selection across Go packages and the complete
`python/tests/` directory, with DuckDB enabled. Use independent, dedicated Redis
Software 8.8.0 RAM fixtures, three shards each. `make -C go redis-up` and
`software-setup.sh --exec` verify active scaling factor 4, six Search workers,
mnp routing, 32 connections and noeviction before execution. Test packages run
sequentially against each database, without Go test caching. Connections use
verified TLS. Host/client: macOS ARM64. No performance measurement is claimed.
Operational artifacts and credentials remain private.

Python uses 3.14.10 with the repository's `test,candidate-tests,workflow-tests,
plotting-tests` extras, including DuckDB 2.0.1, PyArrow 26.0.1, pandas 3.1.2,
Polars 2.2.0 and SQLAlchemy 2.1.10. R prerequisites are installed separately:
DBI 1.4.0, adbi 0.1.3 and adbcdrivermanager 0.25.0.

Commands (fixture environment values omitted):

```sh
make -C go test-software TEST_ARGS='-run ^TestSQL'
# Python/guide/ADBC commands run under software-setup.sh --exec after its gates:
python -m pytest -v -ra --junitxml=python.xml python/tests/
python python/scripts/check_integration_guide.py TOOL --require-read-write
# TOOL is each of pandas, polars, sqlalchemy, pyarrow.
cd go/validation
uv run pytest -q -ra --junitxml=validation.xml tests/
```

The validation environment resolves the upstream validation source through the
repository's existing UV configuration. No generated lockfile or raw JUnit/log
artifact is committed.

## Failures and fixes

The initial Python run found 22 failures. Five were missing R packages; install
those prerequisites instead of suppressing the tests. The remaining failures
were managed scenarios opened through paths missed by the earlier DBAPI fixture
update: low-level native IPC handles, DuckDB ATTACH, SQLAlchemy engines, Polars
URI reads, and runnable guide helpers. Explicitly select managed connection
options for those workflows. Polars URI reads expose no database-options argument,
so explicitly qualify their existing managed tables with `public`.

The expanded run exposed missing managed options inside generated notebook and
Streamlit subprocess code. Apply the same explicit options in generated reader
code, including the other optional subprocess workflows, while preserving the
separate ordinary live-default regression.

Datasets 5.2.0 independently reproduces the existing 5.1.0 empty-save upstream
bug: zero `_data_files` shards produce `IndexError("list index out of range")`
on reload. The Redis-free regression demonstrates this independently of the
driver. Extend the existing strict expected-failure classification to that exact
version and signature only; unknown versions or errors still fail. The explicit
one-shard empty workflow passes. The four existing adbi 0.1.3 binding expected
failures are unchanged. Neither expected failure is reported as a passing feature.

## Results

- Complete expanded Python directory: **98 passed, 22 skipped, 6 xfailed**,
  zero failures, in 54.88 seconds.
- All four CI guide checks (pandas, Polars, SQLAlchemy, PyArrow) pass with required
  read/write output evidence. The guide blocks now explicitly select managed
  mode, matching their runnable helpers and their analytical purpose.
- Upstream ADBC validation: **583 passed, 1 skipped, 3 subtests passed**,
  zero failures, in 162.45 seconds. The one skip is unsupported multi-statement
  transactions; autocommit remains the contract.
- Complete SQL selection across all Go packages: **451 top-level tests passed,
  33 skipped, zero failures** (484 selected), root package 1039.325 seconds.
  The skips are 31 Arrow-module capability/profile gates, one explicit
  module-absent fixture gate, and one Flex-only temporary-table counter test.
  This was the standard Software RAM fixture; optional Arrow-module and Flex
  profiles were not substituted or claimed as validated.

The 22 Python skips are the existing optional profile gates: Ibis/MLflow (5),
Beam (2), dbt adapter (1), Quarto (1), Kestra runtime (2), Mage (2), model tools
(5: XGBoost/PyTorch/TensorFlow/Keras/Transformers), orchestrators (3:
Kubeflow/Metaflow/Fivetran SDK), and Spark (1). The full directory was collected;
these optional deployment/dependency profiles were not validated by this run.

## Review

Reviewed the diff: connection changes affect only explicitly managed test/example paths,
ordinary clients still default to live, and live ownership, snapshots,
replacement consent and cleanup assertions are unchanged. No raw test
logs, endpoints, credentials or external runtime artifacts enter the commit.
Python syntax compilation and `git diff --check` passed. No new Go implementation
changes were needed after the complete SQL run. This is agent review, not
maintainer approval. Dedicated Software containers were removed after validation.
