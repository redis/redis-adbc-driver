# Inventory

2026-12-04; see [intent](intent.md), [spec](spec.md), [plan](plan.md) and [validation](validation.md).

This lists every leaf test that failed in run 1 (the root package on the Flex fixture, before any change) with its outcome in run 3 (the same run, with this change). A failed subtest counts and its failed parent does not. When a subtest didn't run in run 3, because its parent asserted a refusal and skipped first, the parent's outcome is shown.

A script generated the tables from the two runs' `go test -json` logs. The Run-1 group comes from the first matching failure text:

- **ALTER refused**, **CREATE INDEX refused** and **other refusal**: Flex mode's `NotImplemented` refusal, reached by a test that had no Flex expectation.
- **inconclusive detection**: a limited ACL user couldn't create the detection index.
- **default-mode store**: a store or connection built in default mode, refusing a table that Flex mode created.
- **SORTABLE refused**: a default-mode application index definition, which Search on Flex rejects.
- **index aggregate plan**: an assertion that an aggregate runs in the index.
- **plan or other**: everything else, classified by hand (see [spec](spec.md)).

In the Run 3 column:
- "asserts the refusal of …" is a test that now requires Flex mode's exact refusal and then skips;
- "Flex mode doesn't use …" is `skipFlexPlan`, reached only after the test found the default-mode plan wasn't selected;
- every "fail" is a (b) failure, filed separately.

The first-message cells are cut at 110 characters, and runs of a repeated character are shortened to one character and an ellipsis.

## Summary

| Run-1 group | Failed | Run 3 pass | Run 3 skip | Run 3 fail |
|---|---|---|---|---|
| ALTER refused | 95 | 3 | 92 | 0 |
| CREATE INDEX refused | 2 | 0 | 2 | 0 |
| other refusal | 74 | 0 | 73 | 1 |
| inconclusive detection | 7 | 6 | 1 | 0 |
| default-mode store | 37 | 22 | 15 | 0 |
| SORTABLE refused | 6 | 5 | 1 | 0 |
| index aggregate plan | 3 | 3 | 0 | 0 |
| plan or other | 86 | 60 | 22 | 4 |
| total | 310 | 99 | 206 | 5 |

## ALTER refused (95)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestACLDriverUser` | ALTER TABLE it_acl_s.t ADD COLUMN qty INTEGER DEFAULT 7: Not Implemented: [redis] Flex mode does not support … | skip: asserts the refusal of ALTER TABLE |
| `TestAdoptHashes` | ALTER TABLE it_ad_users ADD COLUMN private_note VARCHAR: Not Implemented: [redis] Flex mode does not support … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCompactIntegerTuples` | ALTER TABLE it_compact_integer ADD COLUMN d SMALLINT DEFAULT 11: Not Implemented: [redis] Flex mode does not … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterMultiDbt` | alter table it_am_s.osc add column "extra" character varying(256), add column "extra2" BIGINT: Not Implemente… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterMultiMixed` | ALTER TABLE it_am_mix ADD COLUMN w integer DEFAULT 5, ADD CONSTRAINT w_pos CHECK (w > 0): Not Implemented: [r… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterMultiAtomic` | ALTER TABLE it_am_atom ADD CONSTRAINT id_pos CHECK (id > 0): Not Implemented: [redis] Flex mode does not supp… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterMultiErrors` | ALTER TABLE it_am_err ADD COLUMN x integer, ALTER COLUMN id TYPE bigint | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterLeftoverAttribute` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterMultiConcurrent` | unexpected concurrent ALTER failure: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterNotNull` | ALTER TABLE it_nn ALTER COLUMN v SET NOT NULL: | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterNotNullMissing` | ALTER TABLE it_nn_miss ADD COLUMN d integer DEFAULT 5: Not Implemented: [redis] Flex mode does not support AL… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeValues` | ALTER TABLE it_at_val ALTER f TYPE int: | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeConstraints` | ALTER TABLE it_atc ALTER COLUMN v TYPE int: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeMulti` | ALTER TABLE it_atm DROP COLUMN gone: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeViews` | ALTER TABLE it_atv ALTER COLUMN a TYPE bigint: | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeConcurrent` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeCancel/context` | ALTER did not pause during a real rewrite: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeCancel/statement` | ALTER did not pause during a real rewrite: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeClose` | ALTER did not pause during a real rewrite: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeLostLease` | ALTER did not pause during a real rewrite: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeBig` | ALTER TABLE it_atb DROP COLUMN k: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeCleanupDuringCursor` | ALTER did not pause during a real rewrite: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterType` | ALTER TABLE it_at ALTER COLUMN c TYPE integer: | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCommentRename` | ALTER TABLE it_cmt_r RENAME COLUMN label TO name: Not Implemented: [redis] Flex mode does not support ALTER T… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCreateTableComment` | ALTER TABLE it_cmt_ct ADD COLUMN extra VARCHAR COMMENT 'Added later': Not Implemented: [redis] Flex mode does… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLConstraintForms` | ALTER TABLE it_con_forms ADD COLUMN ref_id integer constraint ref_fk references it_con_parent (id) on delete … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckInsert` | ALTER TABLE it_chk_ins ALTER COLUMN amount SET DEFAULT -1: Not Implemented: [redis] Flex mode does not suppor… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckIngest` | ALTER TABLE it_chk_ing ALTER COLUMN label SET DEFAULT 'bad': Not Implemented: [redis] Flex mode does not supp… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckDefinition` | ALTER TABLE it_chk_names ADD COLUMN d integer check (d > 0) check (a > 1): Not Implemented: [redis] Flex mode… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckAlter` | ALTER TABLE it_chk_alt ADD CHECK (v >= 0): error "Not Implemented: [redis] Flex mode does not support ALTER T… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckLifetime` | ALTER TABLE it_chk_life RENAME TO it_chk_life2: Not Implemented: [redis] Flex mode does not support ALTER TAB… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckMetadata` | ALTER TABLE it_chk_meta DROP CONSTRAINT it_chk_meta_a_check: Not Implemented: [redis] Flex mode does not supp… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCheckTemp` | ALTER TABLE it_chk_tmp ADD COLUMN c integer DEFAULT 3 CHECK (c > b): Not Implemented: [redis] Flex mode does … | skip: asserts the refusal of ALTER TABLE |
| `TestCreationZoneDefault` | ALTER TABLE it_cz_def ADD COLUMN added TIMESTAMPTZ DEFAULT '2024-07-01 12:00': Not Implemented: [redis] Flex … | skip: asserts the refusal of ALTER TABLE |
| `TestCreationZoneCheck` | ALTER TABLE it_cz_chk ADD CONSTRAINT before_2025 CHECK (tz < '2025-01-01 00:00'): Not Implemented: [redis] Fl… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDeclarationMetadataLifecycle` | ALTER TABLE it_decl_parent RENAME COLUMN a TO aa: Not Implemented: [redis] Flex mode does not support ALTER T… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDeclarationAlterAndArrowReplacement` | ALTER TABLE it_decl_epoch_child ADD CONSTRAINT parent_fk FOREIGN KEY(parent_id) REFERENCES it_decl_epoch_pare… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultRestrictedGrammar` | ALTER TABLE it_default_grammar ALTER b SET DEFAULT 1 IS NULL: Not Implemented: [redis] Flex mode does not sup… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTypeRetainedDefault` | ALTER TABLE it_retained_default ALTER v TYPE integer: Not Implemented: [redis] Flex mode does not support ALT… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultErrorTiming` | ALTER TABLE it_default_timing ALTER bad SET DEFAULT ('bad'::text)::integer: Not Implemented: [redis] Flex mod… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultDeferredTypmods` | ALTER TABLE it_default_typmods ADD c CHAR(3) DEFAULT 'abc', ALTER c SET DEFAULT 'abcd': Not Implemented: [red… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultBoundAndIngest` | ALTER TABLE it_default_bound ALTER b SET DEFAULT 5: Not Implemented: [redis] Flex mode does not support ALTER… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultSideEffects` | ALTER TABLE it_default_effect ALTER s SET DEFAULT set_config('application_name',current_setting('application_… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultsValidation` | ALTER TABLE it_def_ok ADD COLUMN c INTEGER DEFAULT a: error "Not Implemented: [redis] Flex mode does not supp… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAddColumnDefault` | ALTER TABLE it_def_add ADD COLUMN qty INTEGER DEFAULT 7: Not Implemented: [redis] Flex mode does not support … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterColumnDefault` | ALTER TABLE it_def_alt ALTER COLUMN qty SET DEFAULT 40 + 2: Not Implemented: [redis] Flex mode does not suppo… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAddColumnDefaultConcurrentInsert` | ALTER TABLE it_def_race ADD COLUMN extra INTEGER DEFAULT 11: Not Implemented: [redis] Flex mode does not supp… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDefaultsTemp` | ALTER TABLE it_def_tmp ADD COLUMN c INTEGER DEFAULT 3: Not Implemented: [redis] Flex mode does not support AL… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/after_descriptor_read/plain` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/after_descriptor_read/if_exists` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/after_descriptor_read/replacement_under_old_name` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/before_private_metadata_removal/plain` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/before_private_metadata_removal/if_exists` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDrop/before_private_metadata_removal/replacement_under_old_name` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenameDuringDropTemp` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLFunctionsIssueTable` | alter table it_fx_t add constraint k check (nosuchfunc(id) > 0) | pass |
| `TestSQLFunctionsEveryPosition` | ALTER TABLE it_fx_t ADD COLUMN c INTEGER DEFAULT nosuchfunc(NULL) | pass |
| `TestSQLFunctionsStoredBefore` | ALTER TABLE it_fx_oldc DROP CONSTRAINT it_fx_oldc_check: Not Implemented: [redis] Flex mode does not support … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLNewFeatureErrorsAndMetadata` | ALTER TABLE it_new_meta ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (START WITH 7): Not Implemented: [re… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLLengthDefaults` | ALTER TABLE it_len_d ALTER COLUMN v SET DEFAULT 'wxyz': Not Implemented: [redis] Flex mode does not support A… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLLengthMetadata` | ALTER TABLE it_len_m ADD COLUMN m varchar(2): Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLNaNWritePaths` | ALTER TABLE it_nan_add ADD COLUMN x DOUBLE PRECISION DEFAULT 'NaN', ADD COLUMN n DOUBLE PRECISION DEFAULT 'Na… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLNarrowExactScan` | ALTER TABLE it_narrow ADD COLUMN later BIGINT DEFAULT 9007199254740993: Not Implemented: [redis] Flex mode do… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLNumericNotEqualIndex` | ALTER TABLE it_numeric_neq ADD COLUMN d SMALLINT DEFAULT 3: Not Implemented: [redis] Flex mode does not suppo… | skip: asserts the refusal of ALTER TABLE |
| `TestRetainedPartitionAPIPrepublicationSnapshotLifetime/schema` | ALTER TABLE it_retained_publication_failure ADD COLUMN added TEXT: Not Implemented: [redis] Flex mode does no… | skip: asserts the refusal of ALTER TABLE |
| `TestRetainedSourceCaptureExactLargeIDsAndMissingValues` | ALTER TABLE it_retained_capture_large_ids ADD COLUMN added BIGINT DEFAULT 17: Not Implemented: [redis] Flex m… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLPrimaryKeyAlter` | ALTER TABLE it_pk_alt ADD PRIMARY KEY (id): | skip: asserts the refusal of ALTER TABLE |
| `TestSQLPrimaryKeyLifetime` | ALTER TABLE it_pk_life RENAME COLUMN a TO aa: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLPrimaryKeyConcurrent` | Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRekeyDefaultOff` | ALTER TABLE it_rk_off RENAME TO it_rk_off2: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRekeyConnectionOption` | ALTER TABLE it_rk_conn2 RENAME TO it_rk_conn3: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRekeyFieldsAndCleanup` | ALTER TABLE it_rk_fields DROP COLUMN kept: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRekeyInformationSchema` | ALTER TABLE it_rk_is RENAME TO it_rk_is2: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRenamedColumnNames` | ALTER TABLE it_ren RENAME COLUMN a TO renamed: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRowValueKeysetBound` | ALTER TABLE it_rv_ks ADD COLUMN m INTEGER DEFAULT 5: Not Implemented: [redis] Flex mode does not support ALTE… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLScalarAggregateScanEquivalent` | ALTER TABLE it_scalar_reuse ADD COLUMN d SMALLINT DEFAULT 11: Not Implemented: [redis] Flex mode does not sup… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLScanProjectionBothAPIs` | ALTER TABLE it_scan_projection ADD COLUMN stamp TIMESTAMP DEFAULT TIMESTAMP '2026-10-21 12:34:56.123456': Not… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLSchemaScopeChecks` | ALTER TABLE it_sc1.c ADD CHECK (it_sc1.c.b < 100): Not Implemented: [redis] Flex mode does not support ALTER … | skip: asserts the refusal of ALTER TABLE |
| `TestSharedScanExactResults` | ALTER TABLE it_shared_scan_exact ADD COLUMN amount DECIMAL(12,2): Not Implemented: [redis] Flex mode does not… | skip: asserts the refusal of ALTER TABLE |
| `TestSnapshotStatisticsPresenceOnlyAndDenial` | ALTER TABLE it_stat_presence ADD COLUMN later INTEGER DEFAULT 7: Not Implemented: [redis] Flex mode does not … | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterTable` | ALTER TABLE it_alter RENAME COLUMN name TO label: Not Implemented: [redis] Flex mode does not support ALTER T… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterCleanupResumes` | ALTER TABLE it_resume DROP COLUMN ghost: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLInformationSchema` | ALTER TABLE it_customers RENAME COLUMN name TO full_name: Not Implemented: [redis] Flex mode does not support… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLTruncate` | ALTER TABLE it_trunc ADD COLUMN qty INTEGER: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLDropBehaviorKeywords` | ALTER TABLE it_dropkw DROP COLUMN b CASCADE: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAlterViewRename` | ALTER TABLE it_av_table RENAME TO it_av_other: error "Not Implemented: [redis] Flex mode does not support ALT… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLKeyPrefixesNotReused` | ALTER TABLE it_sr_names RENAME TO it_sr_names2: Not Implemented: [redis] Flex mode does not support ALTER TAB… | skip: asserts the refusal of ALTER TABLE |
| `TestSubstraitIntegrationExact` | ALTER TABLE it_sub_exact ADD COLUMN extra INT: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestSQLTagLevels` | ALTER TABLE it_tag_up ADD COLUMN s2 VARCHAR DEFAULT 'x ': Not Implemented: [redis] Flex mode does not support… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLTagOlderTables` | ALTER TABLE it_tag_old ALTER COLUMN s TYPE VARCHAR USING s: Not Implemented: [redis] Flex mode does not suppo… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLTempTables` | ALTER TABLE it_tmp RENAME COLUMN label TO tag: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestRESP3Queries` | ALTER TABLE it_resp3 ADD COLUMN extra INTEGER: Not Implemented: [redis] Flex mode does not support ALTER TABLE | skip: asserts the refusal of ALTER TABLE |
| `TestTimestampTextOffsetSQL` | ts = '2024-01-05 10:00:00-05': query "*" (residual true), want @ts:[1704448800000000 1704448800000000] | pass |
| `TestTimeTZColumns` | ALTER TABLE it_ttz ADD COLUMN d TIMETZ(0) DEFAULT '12:00:00.6+05': Not Implemented: [redis] Flex mode does no… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLWideHashFetchBothAPIs` | ALTER TABLE it_wide_hash_fetch ADD COLUMN stamp TIMESTAMP DEFAULT TIMESTAMP '2026-10-21 12:34:56.123456': Not… | skip: asserts the refusal of ALTER TABLE |

## CREATE INDEX refused (2)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestSQLNamedIndexAndMatView` | CREATE INDEX CONCURRENTLY IF NOT EXISTS it_new_idx_label ON it_new_idx USING btree(label) INCLUDE(id) WITH (f… | skip: asserts the refusal of CREATE INDEX |
| `TestSQLNewFeatureSQLStatesAndDependencies` | CREATE INDEX it_new_dependency_v_idx ON it_new_dependency(v): Not Implemented: [redis] Flex mode does not sup… | skip: asserts the refusal of CREATE INDEX |

## other refusal (74)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestSQLDistinctCollisionVerification` | Not Implemented: [redis] Flex mode does not support unbounded server pipelines or adopted indexes | skip: asserts the refusal of unbounded server pipelines or adopted indexes |
| `TestSQLAutoIngestOwnershipAndFailedRefresh` | CREATE MATERIALIZED VIEW it_new_refresh AS SELECT 100/id AS n FROM it_new_bulk: Not Implemented: [redis] Flex… | skip: asserts the refusal of materialized views |
| `TestLiveEvolutionSourcePreservation` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveEvolutionResumeCancelAndIdentity` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveEvolutionIndexRefusalAndLostCleanup` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowGeneratedKeysAndStreams` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowRefusesBeforeInput` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowInputChecks` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowBoundsAndPartialFailure` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowUnknownReplyDoesNotReplay` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowSubmittedCollisionAndCancellation/true` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowSubmittedCollisionAndCancellation/false` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowReaderFailure` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowSchemaDrift` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowByteBudget` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowConnectionClose` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveArrowAppend` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashesSQLAndRedis` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveGeneratedInsertKeys` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveExactValuesAndSchema` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveIsolationAndManagedTables` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveIndexFailuresAndRecovery` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveUpdateMissingRowRefusesResurrection` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveUnregisterPreservesSource` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeActionsAndOwnership` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergePreflightAndIsolation` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUncertainDeleteAndCancellation/lost_reply` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUncertainDeleteAndCancellation/cancel` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUpdateFailureBoundaries/lost_reply` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUpdateFailureBoundaries/composed_reply` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUpdateFailureBoundaries/vanished` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUpdateFailureBoundaries/permission` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeUpdateFailureBoundaries/registration` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergeLiveSourceAndBinaryKeys` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveMergePreflightComposedReply` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveModeParityEvolutionStreamAndMerge` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveCollectionIncrementalStream` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveCollectionStreamLifecycle` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestMatviewReaderDuringRefresh` | CREATE MATERIALIZED VIEW it_mv_reader AS SELECT id FROM it_mv_reader_source: Not Implemented: [redis] Flex mo… | skip: asserts the refusal of materialized views |
| `TestMatviewMultipleReaderGenerations` | CREATE MATERIALIZED VIEW it_mv_multi AS SELECT id,v FROM it_mv_multi_source: Not Implemented: [redis] Flex mo… | skip: asserts the refusal of materialized views |
| `TestMatviewReaderCleanup/release` | CREATE MATERIALIZED VIEW it_mv_cleanup AS SELECT id FROM it_mv_cleanup_source: Not Implemented: [redis] Flex … | skip: asserts the refusal of materialized views |
| `TestMatviewReaderCleanup/cancel` | CREATE MATERIALIZED VIEW it_mv_cleanup AS SELECT id FROM it_mv_cleanup_source: Not Implemented: [redis] Flex … | skip: asserts the refusal of materialized views |
| `TestMatviewReaderCleanup/connection` | CREATE MATERIALIZED VIEW it_mv_cleanup AS SELECT id FROM it_mv_cleanup_source: Not Implemented: [redis] Flex … | skip: asserts the refusal of materialized views |
| `TestMatviewGenerationRecovery` | CREATE MATERIALIZED VIEW it_mv_recovery AS SELECT 1 AS id: Not Implemented: [redis] Flex mode does not suppor… | skip: asserts the refusal of materialized views |
| `TestMatviewReaderLeasesSurviveIdle` | CREATE MATERIALIZED VIEW it_mv_idle AS SELECT n AS id FROM generate_series(1,12000) s(n): Not Implemented: [r… | skip: asserts the refusal of materialized views |
| `TestMatviewRetirementOpenRecovery` | CREATE MATERIALIZED VIEW it_mv_open_recovery AS SELECT n AS id FROM generate_series(1,12000) s(n): Not Implem… | skip: asserts the refusal of materialized views |
| `TestACLMatviewRetirementOpenRecovery` | CREATE MATERIALIZED VIEW it_mv_acl_recovery AS SELECT n AS id FROM generate_series(1,12000) s(n): Not Impleme… | skip: asserts the refusal of materialized views |
| `TestMatviewReadersRacingPublication` | CREATE MATERIALIZED VIEW it_mv_race AS SELECT n AS id FROM generate_series(1,2000) s(n): Not Implemented: [re… | skip: asserts the refusal of materialized views |
| `TestMatviewLeasePreservesGenerationFence` | CREATE MATERIALIZED VIEW it_mv_fence AS SELECT n AS id FROM generate_series(1,12000) s(n): Not Implemented: [… | skip: asserts the refusal of materialized views |
| `TestMatviewLegacyCollectorRefusesSnapshotGeneration` | CREATE MATERIALIZED VIEW it_mv_gc_fence AS SELECT 9007199254740993::bigint AS id: Not Implemented: [redis] Fl… | skip: asserts the refusal of materialized views |
| `TestLiveHashPartitionCoverageAndOwnership` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionLiveValuesAndStaleRegistration` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionExpiryReleaseAndTampering` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionIndependentProcesses` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionBufferedIdentityAndCancellation/registration` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionBufferedIdentityAndCancellation/cancel` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionBufferedIdentityAndCancellation/connection_close` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionBudgetsAndModeBoundary` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionReadFailuresAndDuplicates/unknown_reply` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionReadFailuresAndDuplicates/permission_refusal` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionReadFailuresAndDuplicates/composed_wrong_type` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionReadFailuresAndDuplicates/duplicate_scan` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionIndexDefinitionChanged` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionEvolutionInvalidatesReaders` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionCachedLayoutFences/evolution` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestLiveHashPartitionCachedLayoutFences/expired_child` | Not Implemented: [redis] Flex mode does not support live HASH tables | skip: asserts the refusal of live HASH tables |
| `TestPartitionManagedCopyOwnership/foreign_index` | Not Implemented: [redis] Flex mode does not support foreign indexes | skip: asserts the refusal of foreign indexes |
| `TestRetainedSourceCaptureApplicationOwnership/foreign_index` | Not Implemented: [redis] Flex mode does not support foreign indexes | skip: asserts the refusal of foreign indexes |
| `TestRetainedSourceCaptureForeignPrefixesAndFilter` | Not Implemented: [redis] Flex mode does not support foreign indexes | skip: asserts the refusal of foreign indexes |
| `TestSQLCatalogOIDLifecycle` | SELECT pg_relation_size('it_cat_oid.t')>0,pg_total_relation_size('it_cat_oid.t')>=pg_relation_size('it_cat_oi… | fail: (b) #828 |
| `TestACLForeignIndexDiscovery` | Not Implemented: [redis] Flex mode does not support foreign_indexes | skip: asserts the refusal of foreign_indexes |
| `TestManagedForeignImportNativeIndexPolicy` | Not Implemented: [redis] Flex mode does not support foreign indexes | skip: asserts the refusal of foreign indexes |
| `TestSQLQuotedNamedIndexes` | CREATE MATERIALIZED VIEW it_quoted_idx.mv AS SELECT * FROM it_quoted_idx.source_rows: Not Implemented: [redis… | skip: asserts the refusal of materialized views |
| `TestSQLForeignIndexDiscovery` | Not Implemented: [redis] Flex mode does not support foreign indexes | skip: asserts the refusal of foreign indexes |

## inconclusive detection (7)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestACLReadOnlyUser` | SELECT id, label FROM it_acl_ro WHERE label LIKE 'a%' ORDER BY id: Not Implemented: [redis] table "public"."i… | pass |
| `TestACLSearchCommandsAndKeys` | SELECT id FROM it_acl_other.t: error "Not Implemented: [redis] table \"it_acl_other\".\"t\" was created in Fl… | pass |
| `TestACLAdopt` | SELECT name FROM it_ad_acl WHERE __key = 'it:ad:acl:2': Not Implemented: [redis] table "public"."it_ad_acl" w… | pass |
| `TestPrunedPartitionPermissions` | Not Implemented: [redis] table "public"."it_partition_pruned_acl" was created in Flex mode: plain-index table… | pass |
| `TestPartitionReaderPermissions` | managed directory replay unexpectedly required a Search cap Not Implemented: [redis] table "public"."it_parti… | pass |
| `TestSQLRBACSelect` | SELECT * FROM it_rbac_allowed: error "Not Implemented: [redis] table \"public\".\"it_rbac_allowed\" was creat… | skip: asserts the refusal of ALTER TABLE |
| `TestStatisticsReadOnlyPermissions` | Not Implemented: [redis] table "public"."it_statistics_acl" was created in Flex mode: plain-index tables requ… | pass |

## default-mode store (37)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestAdoptBlockedRefreshDuringCompaction` | fixture did not stage compaction false Not Implemented: [redis] table "public"."it_ad_compact" was created in… | pass |
| `TestSQLAlterNotNullConcurrent` | Not Implemented: [redis] table "public"."it_nn_race" was created in Flex mode: plain-index tables require adb… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLCommentConcurrent` | Not Implemented: [redis] table "public"."it_cmt_conc" was created in Flex mode: plain-index tables require ad… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit//false` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit//true` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit/Inconsistent_index_state/false` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit/Inconsistent_index_state/true` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit/SEARCH_VALUE_BAD_Inconsistent_index_state/false` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestAlterWaitsBeforeMetadataCommit/SEARCH_VALUE_BAD_Inconsistent_index_state/true` | Not Implemented: [redis] table "public"."it_alter_ready" was created in Flex mode: plain-index tables require… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLLateProjection` | Not Implemented: [redis] table "public"."it_late" was created in Flex mode: plain-index tables require adbc.r… | pass |
| `TestRetainedSourceCaptureApplicationOwnership/adopted` | Not Implemented: [redis] table "public"."it_retained_capture_app" was created in Flex mode: plain-index table… | pass |
| `TestRetainedSourceCaptureApplicationOwnership/application_index` | Not Implemented: [redis] table "public"."it_retained_capture_app" was created in Flex mode: plain-index table… | pass |
| `TestRetainedSourceCaptureLimitsDoNotTruncate/rows` | Not Implemented: [redis] table "public"."it_retained_capture_limits" was created in Flex mode: plain-index ta… | pass |
| `TestRetainedSourceCaptureLimitsDoNotTruncate/keys` | Not Implemented: [redis] table "public"."it_retained_capture_limits" was created in Flex mode: plain-index ta… | pass |
| `TestRetainedSourceCaptureLimitsDoNotTruncate/bytes` | Not Implemented: [redis] table "public"."it_retained_capture_limits" was created in Flex mode: plain-index ta… | pass |
| `TestSQLRekeyResumes` | Not Implemented: [redis] table "public"."it_rk_res" was created in Flex mode: plain-index tables require adbc… | pass |
| `TestSQLRekeyConcurrentStatements` | Not Implemented: [redis] table "public"."it_rk_conc2" was created in Flex mode: plain-index tables require ad… | pass |
| `TestSQLRekeyLease` | Not Implemented: [redis] table "public"."it_rk_lease" was created in Flex mode: plain-index tables require ad… | pass |
| `TestSQLRekeyConcurrentWriters/no_compaction_in_flight` | Not Implemented: [redis] table "public"."it_rk_cw" was created in Flex mode: plain-index tables require adbc.… | pass |
| `TestSQLRekeyTakeoverWait` | Not Implemented: [redis] table "public"."it_rk_tw" was created in Flex mode: plain-index tables require adbc.… | pass |
| `TestSQLRekeyEarlierRename` | Not Implemented: [redis] table "public"."it_rk_er" was created in Flex mode: plain-index tables require adbc.… | pass |
| `TestSQLRekeyAbandonedMessages` | Not Implemented: [redis] table "public"."it_rk_am" was created in Flex mode: plain-index tables require adbc.… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLRekeyDropAbandoned` | Not Implemented: [redis] table "public"."it_rk_drop" was created in Flex mode: plain-index tables require adb… | pass |
| `TestSnapshotIndexReadinessTerminalErrors/permission` | Not Implemented: [redis] table "public"."it_readiness_terminal" was created in Flex mode: plain-index tables … | skip: asserts the refusal of ALTER TABLE |
| `TestSnapshotIndexReadinessTerminalErrors/missing` | Not Implemented: [redis] table "public"."it_readiness_terminal" was created in Flex mode: plain-index tables … | skip: asserts the refusal of ALTER TABLE |
| `TestSnapshotIndexReadinessTerminalErrors/transport` | Not Implemented: [redis] table "public"."it_readiness_terminal" was created in Flex mode: plain-index tables … | skip: asserts the refusal of ALTER TABLE |
| `TestSnapshotIndexReadinessTerminalErrors/other_server_error` | Not Implemented: [redis] table "public"."it_readiness_terminal" was created in Flex mode: plain-index tables … | skip: asserts the refusal of ALTER TABLE |
| `TestSnapshotTruncateIndexReadiness//false` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSnapshotTruncateIndexReadiness//true` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSnapshotTruncateIndexReadiness/Inconsistent_index_state/false` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSnapshotTruncateIndexReadiness/Inconsistent_index_state/true` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSnapshotTruncateIndexReadiness/SEARCH_VALUE_BAD_Inconsistent_index_state/false` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSnapshotTruncateIndexReadiness/SEARCH_VALUE_BAD_Inconsistent_index_state/true` | Not Implemented: [redis] table "public"."it_truncate_private_ready" was created in Flex mode: plain-index tab… | pass |
| `TestSQLTruncateDuringAddColumn` | Not Implemented: [redis] table "public"."it_tr_alt" was created in Flex mode: plain-index tables require adbc… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLAddColumnDuringTruncate` | Not Implemented: [redis] table "public"."it_tr_alt2" was created in Flex mode: plain-index tables require adb… | skip: asserts the refusal of ALTER TABLE |
| `TestSQLTruncateAllOrNone` | Not Implemented: [redis] table "public"."it_tr_a" was created in Flex mode: plain-index tables require adbc.r… | pass |
| `TestSQLDropDuringTruncate` | Not Implemented: [redis] table "public"."it_tr_drop" was created in Flex mode: plain-index tables require adb… | pass |

## SORTABLE refused (6)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestSQLSnapshotCleanupDeniedRecovery` | I/O: [redis] failed to index final snapshot rows: SEARCH_QUERY_BAD Disk index does not support SORTABLE fields | pass |
| `TestAdoptAppIndex` | SEARCH_QUERY_BAD Disk index does not support SORTABLE fields | pass |
| `TestACLAppIndexReader` | SEARCH_QUERY_BAD Disk index does not support SORTABLE fields | pass |
| `TestSQLLeftoverIndexOwnership` | SEARCH_QUERY_BAD Disk index does not support SORTABLE fields | pass |
| `TestLateProjectionDeletedAndCancelled` | SEARCH_QUERY_BAD Disk index does not support SORTABLE fields | skip: Flex mode doesn't use late projection |
| `TestSQLTempSweep` | CREATE TEMP TABLE it_sweep (id INTEGER, v VARCHAR): I/O: [redis] failed to index final snapshot rows: SEARCH_… | pass |

## index aggregate plan (3)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestSQLAggBoolAnyValueCountDistinct` | SELECT g, BOOL_OR(b), BOOL_AND(b), EVERY(b) FROM it_agg GROUP BY g ORDER BY g: not aggregated in the index | pass |
| `TestSQLAggFilter` | COUNT / SUM without FILTER: not aggregated in the index | pass |
| `TestSQLScalarFunctions` | SELECT LPAD(CAST(id AS VARCHAR), 3, '0'), COUNT(*) FROM it_fn GROUP BY id ORDER BY id: aggregated in the inde… | pass |

## plan or other (86)

| Test | Run-1 failure | Run 3 |
|---|---|---|
| `TestSQLCheckedParallelInputs` | workers=1 handled=false err=<nil> | pass |
| `TestSQLExecutionDiagnosticsAndStreamTopK` | cap fallback dropped projection inputs | skip: Flex mode doesn't use the aggregate-cap HASH-scan fallback |
| `TestSQLParallelExactTopK` | handled=false err=<nil> | skip: Flex mode doesn't use parallel top-K row-ID ranges |
| `TestSQLExactCountDistinct` | SELECT COUNT(DISTINCT v), COUNT(DISTINCT s), COUNT(DISTINCT v,s) FROM it_distinct_exact: ok=false err=<nil> | skip: Flex mode doesn't use Search COUNT(DISTINCT) reducers |
| `TestSQLDistinctPagesAndShards` | page strategy: false <nil> | skip: Flex mode doesn't use Search COUNT(DISTINCT) reducers |
| `TestSQLDistinctTupleResidual` | SELECT s,COUNT(DISTINCT v) FROM it_distinct_residual WHERE s<>'' GROUP BY s: false <nil> | skip: Flex mode doesn't use Search COUNT(DISTINCT) reducers |
| `TestSQLDropDuringRename` | rename boundary was not exercised | skip: asserts the refusal of ALTER TABLE |
| `TestSQLEmptyReadsNothing` | an ordered scan read map[hmget:4], want FT.AGGREGATE | fail: (b) #829 |
| `TestSQLExactSums` | SELECT sum(x), avg(x) FROM it_xs_frac | pass |
| `TestSQLPushdownSumNulls` | SELECT g, avg(i) FROM it_xs_nulls GROUP BY g ORDER BY g should run in the index | pass |
| `TestSQLExpressionTraversalAggregateScopes` | exact: ordinary aggregate pushdown eligibility changed: false | pass |
| `TestSQLOuterAggregatePushdown` | the outer-level SUM(g.v) doesn't run in the index | pass |
| `TestSQLGroupingSetsPushdown` | SELECT region, product, COUNT(*), SUM(qty) FROM it_gs_sales GROUP BY ROLLUP (region, product) | fail: (b) #830 |
| `TestSQLIntervalAggregates` | exact: COUNT(*) GROUP BY g in FT.AGGREGATE: false | pass |
| `TestSQLIssue232RepeatedGrouping/exact` | SELECT DISTINCT state, state FROM it_bug232 ORDER BY state: index aggregation = false in mode exact | pass |
| `TestSQLIssue232RepeatedGrouping/all` | SELECT DISTINCT state, state FROM it_bug232 ORDER BY state: index aggregation = false in mode all | pass |
| `TestSQLNaNAggregates` | SELECT MAX(x), MIN(x), SUM(x), AVG(x) FROM it_nan_agg: in the index false, want true | pass |
| `TestSQLParallelAggregates` | expected admitted scan error: handled=true err=<nil> | skip: Flex mode doesn't use a Search index for unfiltered exact-directory aggregates |
| `TestBalancedPartitionReads` | descriptor 0 has 0 rows, expected 625 | pass |
| `TestBoundedScanRejectsBuildingIndex` | building index must reject before opening a cursor, got <nil> | pass |
| `TestBoundedScanReadinessTransitions/after_open` | unsafe first page: <nil> | pass |
| `TestBoundedScanReadinessTransitions/between_pages` | unsafe page exposed 256 rows: <nil> | pass |
| `TestBoundedScanReadinessTransitions/during_page` | unsafe page exposed 256 rows: <nil> | pass |
| `TestBoundedScanReadinessTransitions/between_ranges` | unsafe page exposed 256 rows: <nil> | pass |
| `TestOrdinaryBuildingIndexUsesHashFallback` | ordinary read lost complete HASH fallback | pass |
| `TestSQLPartitionedGroupCapRecovery` | late=false SELECT COUNT(DISTINCT v) FROM it_partition_cap: I/O: [redis] FT.AGGREGATE failed: SEARCH_FLEX_UNSU… | skip: Flex mode doesn't use Search aggregate cursors (group-cap recovery) |
| `TestSQLPartitionedWorkersTopKAndCleanup` | cancellation did not open a real cursor | skip: Flex mode doesn't use Search aggregate cursors (partition cancellation) |
| `TestSQLGroupByRoundedValues` | SELECT b, ts, COUNT(*) FROM it_rgroups WHERE b BETWEEN 0 AND 1000 GROUP BY b, ts: in the index false, want tr… | pass |
| `TestSQLGroupByNanoseconds` | COUNT(t): not in the index | pass |
| `TestSQLRowValuePushdown` | SELECT * FROM it_rv_t WHERE (k1, k2) IN (SELECT k1, k2 FROM it_rv_s WHERE false) read rows: map[hmget:6] | fail: (b) #829 |
| `TestPrefetchDetectsDropAfterProducerEOF` | expected bounded wide HASH scan | skip: Flex mode doesn't use wide HASH page prefetch |
| `TestPrefetchUpdateDeleteAfterDiscovery` | I/O: [redis] FT.AGGREGATE failed: SEARCH_FLEX_UNSUPPORTED_ARGUMENT WITHCURSOR is not supported in Redis Flex | skip: Flex mode doesn't use wide HASH page discovery (FT.AGGREGATE cursor pages) |
| `TestSharedScanUnrestrictedCapStillBoundsSort/SELECT_id_FROM_it_shared_scan_unrestricted` | unbounded Search sort: <nil> | pass |
| `TestSharedScanUnrestrictedCapStillBoundsSort/SELECT_id_FROM_it_shared_scan_unrestricted_WHERE_id_%_7_=_3` | unbounded Search sort: <nil> | pass |
| `TestSharedScanUnrestrictedCapStillBoundsSort/SELECT_id_FROM_it_shared_scan_unrestricted_ORDER_BY___rowid` | unbounded Search sort: <nil> | pass |
| `TestSharedScanFallbacksAndPushdown` | unsupported ordering/plan lost its HASH fallback | pass |
| `TestSharedScanMeasurement` | measurement rows=0 err=I/O: [redis] published snapshot row directory changed | pass |
| `TestSharedScanMultiPageCursor` | expected bounded source | pass |
| `TestSnapshotOrderedLateProjectionGlobalLimits/ORDER_BY_id_LIMIT_2_OFFSET_1` | segmented late plan missing <nil> | pass |
| `TestSnapshotOrderedLateProjectionGlobalLimits/ORDER_BY_id_DESC_NULLS_LAST_LIMIT_2_OFFSET_1` | segmented late plan missing <nil> | pass |
| `TestSnapshotOrderedLateProjectionGlobalLimits/ORDER_BY_id_LIMIT_1` | segmented late plan missing <nil> | pass |
| `TestSnapshotOrderedLateProjectionGlobalLimits/ORDER_BY_id_LIMIT_0` | segmented late plan missing <nil> | pass |
| `TestSnapshotOrderedLateProjectionGlobalLimits/ORDER_BY_id_LIMIT_2_OFFSET_1000` | segmented late plan missing <nil> | pass |
| `TestSnapshotNumericNullOrderVisibility/replace` | null-free snapshot did not preserve indexed sorting and limit false false | pass |
| `TestSnapshotNumericNullOrderVisibility/delete` | null-free snapshot did not preserve indexed sorting and limit false false | pass |
| `TestSnapshotNumericNullOrderVisibility/baseline` | null-free snapshot did not preserve indexed sorting and limit false false | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/denied` | unproved NULL order admitted a bounded index read 0 0 | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/warning` | unproved NULL order admitted a bounded index read 0 0 | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/building` | known incomplete index did not refuse the read <nil> Invalid State | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/incomplete` | known incomplete index did not refuse the read <nil> I/O | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/cancel` | NULL-order proof lost cancellation <nil> | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/info_denied` | known incomplete index did not refuse the read <nil> I/O | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/directory_denied` | known incomplete index did not refuse the read <nil> I/O | pass |
| `TestSnapshotNumericNullOrderUnavailableProof/info_warning` | known incomplete index did not refuse the read <nil> I/O | pass |
| `TestSnapshotPartitionFilteredCandidates/tag` | 0 of 4 filtered partitions read span-bounded Search candidates (0 row-ID queries) | pass |
| `TestSnapshotPartitionFilteredCandidates/bound_parameter` | 0 of 4 filtered partitions read span-bounded Search candidates (0 row-ID queries) | pass |
| `TestSnapshotPartitionFilteredCandidates/tag_and_residual` | 0 of 4 filtered partitions read span-bounded Search candidates (0 row-ID queries) | pass |
| `TestSnapshotPartitionFilteredCandidates/null_result_values` | 0 of 4 filtered partitions read span-bounded Search candidates (0 row-ID queries) | pass |
| `TestSQLSelectDistinct` | SELECT DISTINCT g, v should run as an index GROUPBY | pass |
| `TestSQLInexactConstantPushdown` | SELECT i FROM it_inexact WHERE i = 2: query "*", residual true; want an index query only | pass |
| `TestSQLErrorStates` | ALTER TABLE it_err2 ADD CONSTRAINT x_pos CHECK (x > 0): | pass |
| `TestSQLStreamResults/streams_in_insertion_order` | row count 25000, want -1 for a stream | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/ORDER_BY_in_the_index` | count 25000, 25000 ids, <nil> | pass |
| `TestSQLStreamResults/releasing_early_deletes_the_cursor` | cursor 0 was open after Release | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/cancelling_the_context_ends_the_stream` | after cancel: err = <nil>, want Cancelled | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/closing_the_connection_ends_the_stream` | cursor 0 was open after Close | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/cancelling_the_statement_ends_the_stream` | Invalid State: [redis] no query or result to cancel | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/cancelling_the_statement_while_Next_runs` | the stream ended before Cancel | skip: Flex mode doesn't use Search cursor streams |
| `TestSQLStreamResults/LIMIT_and_OFFSET_with_a_residual_filter` | cursor 0 was open after the LIMIT | pass |
| `TestSQLStreamResults/an_error_on_a_later_page` | testing.go:2064: test executed panic(nil) or runtime.Goexit: subtest may have called FailNow on a parent test | pass |
| `TestSQLStreamSnapshotLifetime/finish` | expected a pinned native segmented stream | pass |
| `TestSQLStreamSnapshotLifetime/release` | expected a pinned native segmented stream | pass |
| `TestSQLStreamSnapshotLifetime/cancel` | expected a pinned native segmented stream | pass |
| `TestSQLStreamSnapshotLifetime/connection` | expected a pinned native segmented stream | pass |
| `TestSQLTagExactness` | SELECT COUNT(*) FROM it_tag_t WHERE s = ' ' | pass |
| `TestSQLTagLongValues` | INSERT INTO it_tag_long8 VALUES (0, NULL, NULL), (1, 'w…é', 'w…é'), (2, 'xé…', 'xé…'), (3, 'é…', 'é…'), (4, '… | fail: (b) upstream: Search on Flex TAG cut splitting UTF-8 |
| `TestSQLTagPrefixExpansion` | SELECT COUNT(*) FROM it_tag_wide WHERE s LIKE 'ab01%' | pass |
| `TestSQLOrderByRoundedValues` | SELECT id FROM it_ties ORDER BY b: {sorted:0 widened:0 runsRead:0}, want {sorted:3 widened:0 runsRead:0} | pass |
| `TestSQLOrderByRoundedRuns` | ORDER BY b: {sorted:0 widened:0 runsRead:0}, want {sorted:4 widened:0 runsRead:0} | pass |
| `TestSQLOrderByRoundedSegmentedRuns` | ORDER BY b: {sorted:0 widened:0 runsRead:0}, want {sorted:12 widened:0 runsRead:0} | pass |
| `TestSQLOrderByRoundedAdopted` | {sorted:0 widened:0 runsRead:0}, want runs read by value | pass |
| `TestUnionAllStreamLifecycle/release` | no active child cursor | skip: Flex mode doesn't use Search cursors for limited UNION ALL branches |
| `TestUnionAllStreamLifecycle/context` | no active child cursor | skip: Flex mode doesn't use Search cursors for limited UNION ALL branches |
| `TestUnionAllStreamLifecycle/statement` | no active child cursor | skip: Flex mode doesn't use Search cursors for limited UNION ALL branches |
| `TestUnionAllStreamLifecycle/connection` | no active child cursor | skip: Flex mode doesn't use Search cursors for limited UNION ALL branches |
| `TestUnionAllStreamLifecycle/release_after_child_transition` | child transition did not close left/open right | skip: Flex mode doesn't use Search cursors for limited UNION ALL branches |
