# Validation: refuse new `pg_` schema names

Date: 2026-12-09. Source base: `be4a893e` (`main`). Tested tree: this change as
an uncommitted working tree on `be4a893e`. Author: Claude. Status: focused and
affected suites verified locally; the complete Software suite, the Flex URI
suite, the OSS Cluster API fixture and ADBC validation were not run (below);
human review pending. See [intent](intent.md), [spec](spec.md) and
[plan](plan.md).

## Environment

macOS 26.7.3 on arm64, Go 1.27.5, Docker 29.10.1 with Docker Compose. Image
`redislabs/redis:latest` (`sha256:679d117a…293e6`). The fixture is
`software-setup.sh`'s RAM database with its own Compose project and ports:
Redis 8.8.0, 3 shards, Search, TLS, ACL user and password, noeviction. Every
run went through `software-setup.sh --exec`, which verifies effective 4x QPF
and the noeviction policy through the management API before it runs the
command. Snapshot-harness runs set `REDIS_SNAPSHOT_URI` to the same dedicated
database and ran on their own. The client ran on the macOS host over the Docker
published-port route. No timing is claimed.

## Failing first

On `be4a893e` with only the new test files added:

- `env -u REDIS_URI go test -count=1 -run TestNewSchemaNamesRefusePgPrefix .`
  fails: `createSchema("pg_x")` sends `SADD` (here to an unreachable address,
  so the error is I/O), `pg_catalog` reports `schema "pg_catalog" is read-only`,
  `pg_temp` reports `reserved for temporary tables and views`, and
  `validLiveSchemaName("pg_x")` reports `schema name "pg_x" is reserved`, all
  without a SQLSTATE.
- `TestManagedSchemaNamesRefusePgPrefix` fails: `CREATE SCHEMA pg_it_reserved`,
  `IF NOT EXISTS`, `pg_temp_it_reserved`, unquoted `PG_It_Folded` and `pg_`
  succeed; `CREATE TABLE`, `CREATE TABLE … AS`, views, `CREATE OR REPLACE
  VIEW`, sequences, materialized views and Arrow `create_append`/`replace`
  into the missing `pg_it_reserved` succeed and add the schema.
- `TestLegacyPgSchemaStaysUsable` fails only on the new expectations
  (`CREATE SCHEMA [IF NOT EXISTS] pg_it_legacy` returned `42P06`/succeeded, and
  `CREATE TABLE` after `DROP SCHEMA` re-created the schema); the planted
  schema's tables, views, sequences, Arrow table and `DROP SCHEMA … CASCADE`
  already worked.
- `TestLiveSchemaNamesRefusePgPrefix` fails: live `CREATE SCHEMA pg_it_live`,
  `IF NOT EXISTS` and `ALTER SCHEMA it_live_src RENAME TO pg_it_live` report
  `schema name "pg_it_live" is reserved` without a SQLSTATE.

## Checks and results

1. Unit-only pass: `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: all
   packages `ok`. Without `REDIS_URI`, integration tests skip, so this pass
   does not show Redis compatibility. `gofmt -l .` prints nothing, and
   `go vet ./...` passes. `TestNewSchemaNamesRefusePgPrefix` passes and sends
   no Redis command.
2. New ordinary tests: `TestManagedSchemaNamesRefusePgPrefix` and
   `TestLegacyPgSchemaStaysUsable` pass.
3. New snapshot-harness tests: `TestLiveSchemaNamesRefusePgPrefix`,
   `TestUnmanagedArrowCreateRefusesPgSchema` and the extended
   `TestSnapshotCatalogSelectionGenerationAndBoundaries` pass. With only the
   `registerUnmanagedExpected` check removed,
   `TestUnmanagedArrowCreateRefusesPgSchema` fails (the create succeeds,
   consumes input, writes `new:one` and adds the schema), so that check is the
   one that refuses it; the check was restored before the final runs.
4. Affected ordinary suites:
   `go test -count=1 -p 1 -v -run 'Sequence|View|Unmanaged|Ingest|Schema|Catalog|Matview|MatView|Materialized|Adopt|Import|Temp|Comment' .`:
   236 passed, 0 failed, 124 skipped (105 need `REDIS_SNAPSHOT_URI` and are
   covered by check 5; 9 need a Software cluster fixture; the rest are opt-in
   profiles and a subprocess helper).
5. The same selection with `REDIS_SNAPSHOT_URI` set: 341 passed, 0 failed, 19
   skipped (9 need `REDIS_SNAPSHOT_CLUSTER_URI`; 10 are opt-in profiles,
   diagnostics and a subprocess helper). It includes every `TestLiveSchema*`
   test, the catalog tests and the temporary-object suites.
6. Documentation: the new change-record links resolve (relative-link check of
   the four files); the edits to
   [driver-reference.md](../../../driver-reference.md) and
   [live-hash-tables.md](../../../live-hash-tables.md) add no links.
   `scripts/check_docs.py` needs a built MkDocs site and was not run.

## Not run

- The complete `make -C go test-software` suite, `make -C go test-flex-uri`
  (Flex v2 fixture), the OSS Cluster API fixture and `make -C go validate`.
  The new integration tests have no Flex-specific branch other than skipping
  materialized views, which Flex mode refuses.
- `pgdiff`: no differential case was added. The PostgreSQL behavior was
  checked by hand instead, in a local `postgres:19.0` container (PostgreSQL
  19.0, aarch64) with `psql` at `VERBOSITY verbose`: `CREATE SCHEMA pg_x`,
  `CREATE SCHEMA IF NOT EXISTS pg_catalog` and `CREATE SCHEMA pg_temp` each fail
  with `42939: unacceptable schema name "…"` and detail `The prefix "pg_" is
  reserved for system schemas.`; `CREATE SCHEMA "PG_x"` succeeds; `CREATE TABLE
  pg_y.t (a int)` fails with `3F000` (see the spec on implicit creation).
