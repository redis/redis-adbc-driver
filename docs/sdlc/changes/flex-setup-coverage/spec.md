# Spec

2026-12-05; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Rules

- Flex paths branch only on `h.isFlex()` or an existing `flex` variable. Default mode runs the same statements and assertions in the same order. Default code that moved went into `else` or `if !h.isFlex()` blocks with its SQL text unchanged.
- A Flex path checks results; it doesn't only skip. No assertion is weakened and no skip is broadened.
- A refusal is still asserted with the #838 helpers (`execOrSkipFlex`, `skipFlexStatement`, `checkFlexRefusal`, `flexRefusalOr`), which check the status, the message and, with #839, SQLSTATE `0A000`.
- A rename that a test uses as a step, not as the subject, may use a single `RENAME TO` with `adbc.redis.rename_rekey=true` in Flex mode.
- Where Flex mode plans differently, the Flex path uses the #838 expectations: exact-directory scans, no server tuple visibility, stores built with `flex: h.isFlex()`, and `"* residual"` plans on snapshot overlays.
- Each Flex branch says in a comment what Flex mode doesn't cover, such as rows written before a column existed, which only ALTER can make.

## Classes

- **S** (setup): the refused statement only built the fixture. Flex mode builds an equivalent fixture without it, usually by creating the table with its final columns and inserting the values an ALTER default would have supplied. The test runs to its end.
- **C** (continue): one step of the test is refused, and the rest doesn't depend on it. Flex mode checks the refusal at that step and continues. The test runs to its end.
- **O+** (operation, more checks): the test is about the refused operation. Flex mode runs the checks that don't depend on it first, then ends at the asserted refusal. The test still reports SKIP, which marks partial coverage.
- **O** (operation): the test is about the refused operation, and nothing independent comes before it. Unchanged.

## Tests

The 75 tests of #842, plus `TestRetainedSourceCaptureApplicationOwnership` (one subtest ends at a foreign-index refusal) and `TestSQLRenameDuringDrop` (it passes, but every subtest ends at a refusal).

| Test | Refused statement | Class | Flex mode now |
|---|---|---|---|
| **Group A** | | | |
| `TestSQLCommentRename` | RENAME COLUMN | O+ | TRUNCATE keeps comments; a rekeying RENAME TO moves them; a new table with the old name has none; DROP drops them |
| `TestSQLCreateTableComment` | ADD COLUMN … COMMENT | O+ | inserts and checks a row; the second table, CTAS comments and syntax errors run |
| `TestSQLCommentConcurrent` | staged ADD COLUMN in the race | O+ | races the eight COMMENT ON COLUMN statements without the ALTER, reruns the losers, races table comments |
| `TestSQLConstraintForms` | ADD COLUMN with constraints | O+ | CREATE TABLE syntax errors run |
| `TestSQLCheckInsert` | SET/DROP DEFAULT, DROP CONSTRAINT | S | separate tables created with the failing default, the passing default and without the dropped check; one row gets an explicit NULL |
| `TestSQLCheckIngest` | SET DEFAULT | S | the table is recreated with the default and the same rows; the ingest is still refused by the check |
| `TestSQLCheckDefinition` | ADD COLUMN with CHECK numbering | O+ | inserts a three-column row; CREATE TABLE errors run; ALTER entries use `flexRefusalOr` |
| `TestSQLCheckAlter` | ADD CHECK on existing rows | O+ | five parser errors that come before the refusal (malformed DROP/ADD CONSTRAINT, ADD CHECK, VALIDATE, ALTER VIEW) |
| `TestSQLCheckLifetime` | RENAME TO, RENAME/DROP COLUMN | O+ | TRUNCATE; a rekeying rename (checks, errors naming the new table, rows, GetObjects constraints); stored check text; DROP TABLE metadata |
| `TestSQLCheckMetadata` | DROP CONSTRAINT | O+ | removing the stored checks field drops the broken CHECK; INSERT and UPDATE then work |
| `TestSQLCheckTemp` | ADD COLUMN on a temp table | O+ | MERGE check, GetObjects constraints, TRUNCATE; another connection sees only the permanent table |
| `TestCreationZoneDefault` | ADD COLUMN, SET DEFAULT | O+ | both tables recreated with the columns in CREATE TABLE (same zone); every zone, insert and stored-metadata check runs |
| `TestCreationZoneCheck` | ADD CONSTRAINT | O+ | the table is recreated with the CHECK; every check runs |
| `TestSQLDeclarationMetadataLifecycle` | RENAME COLUMN | O+ | a rekeying rename and TRUNCATE keep the foreign key; DROP and CREATE unbind it |
| `TestSQLDeclarationAlterAndArrowReplacement` | ADD CONSTRAINT FOREIGN KEY | O+ | the child is recreated with the foreign key; Arrow append keeps and replace unbinds the reference |
| `TestSQLDefaultRestrictedGrammar` | SET DEFAULT | O | unchanged |
| `TestSQLAlterTypeRetainedDefault` | ALTER TYPE | O | unchanged |
| `TestSQLDefaultErrorTiming` | SET DEFAULT, TYPE, ADD | O | unchanged |
| `TestSQLDefaultDeferredTypmods` | ADD COLUMN, SET DEFAULT | O | unchanged |
| `TestSQLDefaultBoundAndIngest` | SET DEFAULT | O+ | the bound input is checked unchanged |
| `TestSQLDefaultSideEffects` | SET DEFAULT (same expression) | O+ | the first ALTER's refusal is checked and the test continues (CREATE TABLE has the same default): per-row evaluation and the sequence checks run; ends at the second ALTER |
| `TestSQLDefaultsValidation` | ADD COLUMN … DEFAULT | O | unchanged |
| `TestSQLAddColumnDefault` | ADD COLUMN | O+ | final columns created with the table and rows inserted with the defaults; every predicate, sort, aggregate, join, view, CTAS, DML and stored-field check runs, with `"* residual"` plans on an overlay; ends at RENAME COLUMN |
| `TestSQLAlterColumnDefault` | SET DEFAULT | O | unchanged |
| `TestSQLAddColumnDefaultConcurrentInsert` | ADD COLUMN against a staged INSERT | O | unchanged |
| `TestSQLDefaultsTemp` | ADD COLUMN on a temp table | S | the column and default are in CREATE TEMP TABLE |
| `TestSQLFunctionsStoredBefore` | DROP CONSTRAINT | O+ | removes the CHECK from the stored definition; checks the stored DEFAULT with the unknown function, the explicit insert and the pinned definition and rows; ends at DROP DEFAULT |
| `TestSQLLengthDefaults` | SET DEFAULT | O | unchanged |
| `TestSQLLengthMetadata` | ADD COLUMN | O | unchanged |
| `TestSQLNaNWritePaths` | ADD COLUMN DEFAULT 'NaN' | O+ | Arrow bulk ingestion (append and create) runs |
| `TestSQLPrimaryKeyAlter` | ADD PRIMARY KEY | O | unchanged |
| `TestSQLPrimaryKeyLifetime` | RENAME COLUMN | O+ | TRUNCATE and a rekeying rename keep the key and NOT NULL; CTAS without the key; temp table key; ends at DROP NOT NULL |
| `TestSQLPrimaryKeyConcurrent` | staged ADD PRIMARY KEY | O | unchanged |
| `TestSQLSchemaScopeChecks` | ADD CHECK (qualified) | O+ | the table is recreated with the fourth CHECK; stored names and INSERT checks run; the ALTER scope errors use `flexRefusalOr` |
| **Group B** | | | |
| `TestSQLCompactIntegerTuples` | ADD COLUMN | S | the column is created with the table; with no server tuple visibility, partition results are compared with the serial aggregate |
| `TestSQLNarrowExactScan` | ADD COLUMN, RENAME COLUMN | S | the renamed column is created with the table; the UPDATE and NULL checks run. A Flex plan skip remains before the FT.AGGREGATE cursor on unregistered HASHes |
| `TestSQLNumericNotEqualIndex` | ADD COLUMN, two UPDATEs | S | the column and its final values go in one INSERT, so the table stays one segment and the exact range-union plan holds |
| `TestRetainedSourceCaptureExactLargeIDsAndMissingValues` | ADD COLUMN; later RENAME COLUMN | S | the column and default are created with the table; COMMENT ON COLUMN stands in for the later DDL, and the pinned definition must not have the comment |
| `TestRetainedSourceCaptureApplicationOwnership` | foreign index (one subtest) | O | unchanged |
| `TestRetainedSourceCaptureForeignPrefixesAndFilter` | foreign index | O | unchanged |
| `TestSQLDistinctCollisionVerification` | adopted index | O | unchanged |
| `TestSQLRowValueKeysetBound` | ADD COLUMN (two tables) | S | the column is created with the tables; one INSERT per table, since a second would make an overlay and drop the pushed bounds |
| `TestSQLScalarAggregateScanEquivalent` | ADD COLUMN | S | the column is created with the table; on an overlay, a residual the fast path binds must give the scan's values |
| `TestSQLScanProjectionBothAPIs` | ADD COLUMN | S | the column is created with the table. A LIMIT window that fits in the first directory page comes back detached, as Flex mode intends; its batches must have exactly the requested rows |
| `TestSharedScanExactResults` | ADD COLUMN | S | the column is created with the table |
| `TestSnapshotStatisticsPresenceOnlyAndDenial` | ADD COLUMN | S | the column is created with the table |
| `TestSubstraitIntegrationExact` | ADD COLUMN | S | the table is recreated with the column; ExecuteSchema must still return InvalidArgument |
| `TestSQLTagLevels` | three ADD COLUMNs | S | the columns are created with the table |
| `TestSQLTagOlderTables` | ALTER COLUMN TYPE | O+ | the unknown-fact checks before each rewrite run; each rewrite asserts the refusal |
| `TestRESP3Queries` | ADD COLUMN | C | the refusal is checked; the COUNT runs |
| `TestTimeTZColumns` | ADD COLUMN … TIMETZ DEFAULT | S | a separate table with the TIMETZ default column, filled from the first; same COUNT, MIN and MAX expectations |
| `TestSQLWideHashFetchBothAPIs` | ADD COLUMN | S | the column is created with the table; stores are built in the connection's mode; the unmanaged FT.AGGREGATE discovery race runs in default mode only |
| **Group C** | | | |
| `TestACLDriverUser` | ALTER TABLE (several) | S | the table starts with its final columns, default and constraint; the rename uses rename_rekey |
| `TestAdoptHashes` | ADD COLUMN | C | the ADD COLUMN, plain-rename and DROP COLUMN refusals are checked; renames back with rename_rekey; the source-HASH checks, TRUNCATE, DROP and re-import run |
| `TestSQLRenameDuringDrop` | plain RENAME TO | O | unchanged; `TestSQLRekeyDuringDrop` covers the rekeying rename |
| `TestSQLDropDuringRename` | plain RENAME TO | O | unchanged |
| `TestSQLRenameDuringDropTemp` | plain RENAME TO | O | unchanged |
| `TestSQLNamedIndexAndMatView` | CREATE INDEX | O | unchanged |
| `TestSQLNewFeatureErrorsAndMetadata` | ADD GENERATED AS IDENTITY | O+ | the identity is created in CREATE TABLE; insert, metadata, the SET GENERATED refusal, UUID and sequence checks run; ends at the materialized-view refusal |
| `TestSQLAutoIngestOwnershipAndFailedRefresh` | materialized view | C | the materialized-view and RENAME COLUMN refusals are checked; the owned sequence follows a rekeying rename and goes with DROP |
| `TestSQLNewFeatureSQLStatesAndDependencies` | CREATE INDEX | C | the CREATE INDEX and materialized-view refusals are checked; the table is dropped instead of its column, the disowned sequence survives, and the table is recreated with its final column; the SQLSTATE and DML checks run |
| `TestACLForeignIndexDiscovery` | foreign indexes | O | unchanged |
| `TestSQLRBACSelect` | plain RENAME TO | S | the rename uses rename_rekey and the grant follows it; restricted peers get the reader's Flex option; the value a Flex-skipped subtest leaves is restored |
| `TestSQLRenamedColumnNames` | RENAME COLUMN | O | unchanged |
| `TestManagedForeignImportNativeIndexPolicy` | foreign indexes | O | unchanged |
| `TestSQLQuotedNamedIndexes` | materialized view | O+ | the quoted-column queries run, with no indexed attribute; ends at the CREATE INDEX and materialized-view refusals |
| `TestSQLAlterTable` | RENAME COLUMN | O | unchanged |
| `TestSQLAlterCleanupResumes` | DROP COLUMN | O | unchanged |
| `TestSQLInformationSchema` | RENAME COLUMN | C | the refusal is checked and the columns are unchanged; the read-only checks run |
| `TestSQLTruncate` | ADD COLUMN, RENAME COLUMN | S | the table starts with its final columns and the same rows; the staged store takes the connection's mode |
| `TestSQLDropBehaviorKeywords` | DROP COLUMN … CASCADE | C | the refusal is checked (CASCADE parsed) and the columns are unchanged; DROP VIEW RESTRICT and DROP TABLE CASCADE run |
| `TestSQLAlterViewRename` | plain RENAME TO | C | the plain-rename refusal is checked; with rename_rekey, "already exists as a view" is checked; the other view checks run |
| `TestSQLKeyPrefixesNotReused` | plain RENAME TO | S | the rename uses rename_rekey, and its fresh identity must not have been used before either |
| `TestSQLTempTables` | RENAME COLUMN | C | the RENAME COLUMN, ADD COLUMN and plain-rename refusals are checked; renames there and back with rename_rekey; TRUNCATE and DROP run |
| `TestSQLForeignIndexDiscovery` | foreign indexes | O | unchanged |
| `TestSQLTruncateDuringAddColumn` | ADD COLUMN | O | unchanged |
| `TestSQLAddColumnDuringTruncate` | ADD COLUMN | O | unchanged |

## Not covered in Flex mode

- Rows written before a column existed, and the stored state an ALTER leaves (column renames, type rewrites, added constraints on existing rows). Only ALTER can make them, and Flex mode refuses it.
- `TestSQLRBACSelect/grants_survive_dml_ddl_and_compaction` (`checkSnapshotGrantedGenerations` in `rbac_snapshot_payload_test.go`) still ends at its ADD COLUMN refusal. The Flex path of `TestSQLRBACSelect` restores the value it leaves behind.
- A rekeying-rename variant of `TestSQLRenameDuringDropTemp` would be new coverage, not a Flex path.

## Risks

- A Flex fixture can differ from the default one in ways a later check depends on, such as a single segment instead of an overlay. The Flex paths state which one they make, and their plan expectations follow it (`TestSQLNumericNotEqualIndex`, `TestSQLRowValueKeysetBound`, `TestSQLAddColumnDefault`).
- These tests create more tables and indexes in Flex mode than before, which adds to the number of Search indexes a small Flex database holds at once. Search on disk reserves a write buffer for each index within 60% of the database's RAM; the 256 MiB test database fits about 51 (recorded with #841).
