# Plan

Date: 2026-12-08. Source: `b627263`. Status: complete.
[Intent](intent.md), [specification](spec.md), [validation](validation.md).

1. List every page that describes `redis_adbc` or `adbc_scanner` and every
   inbound `duckdb.md#` link; confirm how `guide_checks.check_duckdb` selects
   the guide's SQL.
2. Restructure the top of `docs/duckdb.md` into the comparison, a `redis_adbc`
   section and an `adbc_scanner` section, moving existing text rather than
   rewriting its facts.
3. Align the DuckDB rows and paragraphs in `setup.md`,
   `integration-installation.md`, `integrations/README.md` and
   `driver-reference.md`.
4. Run the strict docs build, the docs checker, the SQL-block comparison, an
   anchor check and `git diff --check`.

When an extension release ships bound parameters, add them to the comparison's
Reads row.
