// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// executor runs parsed statements against a store.
type executor struct {
	arrowSearchTable *tableMeta // statement-local application index binding
	rbac             *rbacManager
	gpuRequested     bool
	cudaDevice       int
	gpuMetrics       *gpuMetrics
	gpu              *cudaPredicate
	dmlSnapshots     map[string]*tableMeta
	dmlRunning       map[*CTE]bool
	identityOverride string
	store            *store
	// liveSources reads the managed and temporary FROM items of a live write
	// (set only on the isolated live executor; see liveManagedSources).
	liveSources        *liveManagedSources
	retained           *retainedExecution
	partitionNamespace string
	// A validated live capability resolves its one captured foreign copy
	// without enabling connection-wide discovery or importing other sources.
	partitionForeignTable string
	// Set only while binding a proven finite-ID partition. Its native row
	// ownership proof does not authorize an index scan or populate that cache.
	partitionDirectTable *tableMeta
	// sess is the connection's settings (session.go), and schema its
	// current schema.
	sess             *session
	schema           string
	pushdown         string // aggregate pushdown mode
	queryWorkers     int
	workerBudget     *workerBudget
	workerGrant      *atomic.Int64
	telemetry        *scanTelemetry
	aggregateMetrics *partitionMetrics
	diagnostics      *executionDiagnostics
	truncateAdopted  bool
	rekey            bool // RENAME TO also moves the rows (see rekey.go)
	// numericResult is adbc.redis.unconstrained_numeric: the type of
	// top-level unconstrained NUMERIC result columns, or unset (see
	// unconstrained_numeric.go).
	numericResult ColType

	// Per-statement state (see bind.go).
	cache      *execCache
	params     []Value
	paramTypes []ColType
	outer      *evalEnv // row of the enclosing query (correlated subqueries)
	scopes     []*scope
	pendingSq  *Subquery
	ctes       []map[string]*CTE
	// cteLevel[i] is the number of scopes when ctes[i] was pushed: the
	// level of its query, whose enclosing scopes its CTEs see.
	cteLevel []int
	// ctePush holds, while a SELECT's FROM items are resolved, the WHERE
	// conjuncts each CTE reference among them can evaluate (cte_pushdown.go).
	ctePush map[*TableName]*ctePushdown
	// unionAggregateFrom is the derived UNION ALL that the SELECT being planned
	// aggregates over as its only FROM item (streamedUnion).
	unionAggregateFrom       *SelectStmt
	arrowJoinAggregateFrom   *SelectStmt
	arrowPrefixAggregateFrom *SelectStmt
	now                      time.Time // CURRENT_TIMESTAMP etc., fixed per statement
	// noTemp stops unqualified names from resolving to temporary objects
	// (inside permanent views).
	noTemp             bool
	orderedPrefixFrom  *SelectStmt // derived window that may serve a small ordered limit
	orderedPrefixInput *SelectStmt // optional projected FULL join supplying that window
	compactPrefixArms  [2]*CTE     // single-use grouped SUM arms of that FULL join
	// returning is the RETURNING list of the INSERT, UPDATE, DELETE or
	// MERGE being run (see returning.go).
	returning *returning
	// planOnly is set while planning queries whose rows are never read:
	// derived tables, CTEs and views are planned but not run (see empty.go).
	planOnly bool
	// script is set while running a script of several statements, which is
	// a transaction for SET LOCAL (see session.go).
	script bool
	// tz is the session time zone of the statement being run, read from
	// sess when it starts (tzKnown) and after SET (see zone).
	tz      tzZone
	tzKnown bool
	// localLits, while a view or a CHECK is defined, collects the string
	// literals of the expressions bound that are read as timestamps with
	// time zone (see creationzone.go).
	localLits map[*Literal]bool
}

// execResult is the outcome of one statement.
type execResult struct {
	isQuery bool
	cols    []resultColumn
	// Keep the pinned declared shape separate from value-resolved NUMERIC
	// precision/scale when combining bound parameter executions.
	declaredCols []resultColumn
	rows         [][]Value
	affected     int64
	undoColumns  []int // their values are populated only after managed publication
	// stream, if set, holds the rows instead (see stream.go).
	stream array.RecordReader
}

// invalidArg is the error of a statement as an adbc.Error: with its
// SQLSTATE's status if it has one (a data exception is INVALID_DATA, see
// sqlstate.go), and INVALID_ARGUMENT otherwise.
func invalidArg(err error) error {
	return wrapErr(adbc.StatusInvalidArgument, err, "")
}

// resolveTable returns the schema and name a table or view is stored under.
// An unqualified name is this connection's temporary table or view if it has
// one by that name, and otherwise in the current schema; pg_temp.<name> is
// always the temporary one.
func (e *executor) resolveTable(t TableName) (string, string, error) {

	catalog := t.Catalog
	if catalog == "" {
		catalog = e.currentCatalog()
	}
	if err := validateCatalogName(catalog); err != nil {
		return "", "", err
	}
	if err := validateLogicalSchema(t.Schema); err != nil {
		return "", "", err
	}
	schema := t.Schema
	if schema == "" {
		schema = logicalSchema(e.schema)
	}
	if catalog != catalogName && (isTempAlias(schema) || isTempSchema(schema) || schema == liveSchema || schema == foreignSchema) {
		return "", "", errorf(adbc.StatusNotImplemented, "temporary, live and foreign schemas require the redis catalog")
	}
	if catalog == catalogName {
		if (schema == foreignSchema) && !e.store.foreignIndexes && (e.partitionForeignTable == "" || t.Name != e.partitionForeignTable) {
			return "", "", tableNotFound(schema, t.Name)
		}
		if t.Schema == "" && !e.noTemp && e.store.isTempObject(t.Name) {
			e.markTemp()
			return e.store.tempSchema(), t.Name, nil
		}
		if isTempAlias(schema) {
			e.markTemp()
			return e.store.tempSchema(), t.Name, nil
		}
		if isTempSchema(schema) {
			return "", "", tableNotFound(schema, t.Name)
		}
	}
	return catalogSchema(catalog, schema), t.Name, nil
}
func (e *executor) resolveCreate(ctx context.Context, t TableName, temporary bool) (string, string, error) {
	catalog, err := e.targetCatalog(ctx, t.Catalog)
	if err != nil {
		return "", "", err
	}
	if err := validateLogicalSchema(t.Schema); err != nil {
		return "", "", err
	}
	if temporary || isTempAlias(t.Schema) {
		if catalog != catalogName {
			return "", "", errorf(adbc.StatusNotImplemented, "temporary objects require the redis catalog")
		}
		if t.Schema != "" && !isTempAlias(t.Schema) {
			return "", "", errorf(adbc.StatusInvalidArgument, "cannot create a temporary table or view in schema %q (temporary objects are in pg_temp)", t.Schema)
		}
		schema, err := e.store.ensureTempSchema(ctx)
		return schema, t.Name, err
	}
	if isTempSchema(t.Schema) {
		return "", "", errorf(adbc.StatusInvalidArgument, "schema name %q is reserved for temporary tables and views", t.Schema)
	}
	schema := t.Schema
	if schema == "" {
		schema = logicalSchema(e.schema)
	}
	if catalog != catalogName && (schema == liveSchema || schema == foreignSchema) {
		return "", "", errorf(adbc.StatusNotImplemented, "live and foreign objects require the redis catalog")
	}
	return catalogSchema(catalog, schema), t.Name, nil
}

// markTemp records that the statement being planned refers to a temporary
// object (a permanent view must not).
func (e *executor) markTemp() {
	if e.cache != nil {
		e.cache.usedTemp = true
	}
}

func (e *executor) loadTable(ctx context.Context, t TableName) (*tableMeta, error) {
	schema, name, err := e.resolveCatalogTable(ctx, t)
	if err != nil {
		return nil, err
	}
	if m := e.dmlSnapshots[metaKey(schema, name)]; m != nil {
		return m, nil
	}
	if m := e.partitionDirectTable; m != nil && m.Schema == schema && m.Name == name {
		return m, nil
	}
	if e.retained != nil {
		return e.retained.table(ctx, schema, name)
	}
	// Repeated references within one statement use the same immutable view
	// generation. A script's next statement has a new execution cache.
	if e.cache != nil {
		for _, loaded := range e.cache.loaded {
			if loaded.Schema == schema && loaded.Name == name && loaded.matviewRead != nil {
				return loaded, nil
			}
		}
	}
	meta, err := e.store.getTable(ctx, schema, name)
	if _, managed := err.(liveManagedSourceError); managed && e.liveSources != nil {
		// A live write's managed or temporary source, read under its own
		// read snapshot by the parent executor (see liveManagedSources).
		return e.liveSources.load(ctx, t)
	}
	if err == nil && sqlTransactionModes(ctx).requiresManagedSources() && (meta.Live || meta.Unmanaged || meta.Foreign || meta.Adopted) {
		return nil, stateErrorf(stateFeatureNotSupported, "transaction isolation and read-only mode require managed table sources")
	}
	if err == nil {
		meta, err = e.store.pinMatview(ctx, meta)
	}
	if err == nil && meta.Adopted && !meta.KeyRows {
		return nil, errAdoptedByRowID(meta)
	}
	if err == nil {
		// Discovery leaves a registration in the other ownership mode alone;
		// only the statements that name it fail (#811).
		if modeErr := e.store.foreignModeError(meta); modeErr != nil {
			return nil, modeErr
		}
	}
	if err == nil && meta.AppIndex && !(meta.Unmanaged && snapshotOf(ctx) != nil) {
		// getTable just checked the live unmanaged index definition and applied
		// its attributes under this catalog pin. Do not repeat that same
		// FT.INFO before execution. Every new statement still validates it;
		// no application-owned definition or values are cached across pins.
		if err := e.store.loadAppIndex(ctx, meta); err != nil {
			return nil, err
		}
	}
	if err == nil && e.cache != nil {
		e.cache.loaded = append(e.cache.loaded, meta)
	}
	if err == nil {
		// String columns of an older table are checked once (tags.go).
		e.store.startTagCheck(meta)
	}
	return meta, err
}

// execute runs one statement. With so set, a query's rows may be streamed
// (see stream.go).
func (e *executor) execute(ctx context.Context, ps ParsedStmt, params []Value, paramTypes []ColType, so *streamOpts) (res execResult, err error) {
	if e.store != nil && e.store.hasSharedReadView() || sharedSnapshotScope(ctx) {
		if _, ok := ps.Stmt.(*SelectStmt); !ok {
			return execResult{}, sharedSnapshotUnsupported()
		}
		for _, cte := range statementWith(ps.Stmt) {
			if cte.Statement != nil {
				return execResult{}, sharedSnapshotUnsupported()
			}
		}
	}
	if snapshotOf(ctx) == nil {
		if tx, ok := ps.Stmt.(*TransactionStmt); ok && e.retained == nil {
			if snapshotOperationRequestOf(ctx) != nil {
				return execResult{}, errorf(adbc.StatusNotImplemented, "operation preparation requires a write statement")
			}
			if err := cancelled(ctx); err != nil {
				return execResult{}, err
			}
			if tx.Kind == TxnBegin && e.currentCatalog() != catalogName {
				checkCtx, pin, err := e.store.acquireSnapshot(ctx)
				if err != nil {
					return execResult{}, err
				}
				err = e.validateCurrentCatalog(checkCtx)
				pin.release()
				if err != nil {
					return execResult{}, err
				}
			}
			return e.runSession(ctx, ps.Stmt)
		}
		if e.sess != nil && e.sess.inBlock.Load() {
			if res, handled, err := e.executeSQLBlock(ctx, ps, params, paramTypes, so); handled {
				return res, err
			}
		}
	}
	if call, ok := ps.Stmt.(*ManagedUndoStmt); ok {
		if so != nil && so.required {
			return execResult{}, errorf(adbc.StatusNotImplemented, "stream_required requires an incremental SELECT")
		}
		return execResult{affected: 0}, e.runManagedUndoCall(ctx, call, params, paramTypes)
	}

	if e.store != nil && e.store.snapshots && snapshotOf(ctx) == nil {
		if handled, result, err := e.tryLiveDDL(ctx, ps); handled {
			return result, err
		}
		if handled, result, err := e.tryLiveWrite(ctx, ps, params, paramTypes); handled {
			return result, err
		}
		if e.livePointSelect(ctx, ps.Stmt) {
			return e.executeLivePointSelect(ctx, ps, params, paramTypes, so)
		}
		if handled, result, err := e.tryAtomicSnapshotPoint(ctx, ps, params, paramTypes, so); handled {
			return result, err
		}
		result, err := e.executeSnapshot(ctx, ps, params, paramTypes, so)
		if errors.As(err, new(liveWriteRoute)) {
			// The managed write target is a table in a named live schema.
			// Nothing was planned or executed under the released managed pin.
			return e.runLiveWrite(ctx, ps, params, paramTypes)
		}
		return result, err
	}
	return e.executeResolved(ctx, ps, params, paramTypes, so)
}

func (e *executor) executeResolved(ctx context.Context, ps ParsedStmt, params []Value, paramTypes []ColType, so *streamOpts) (res execResult, err error) {
	if e.store.flexEnabled() {
		switch stmt := ps.Stmt.(type) {
		case *InsertStmt, *UpdateStmt, *MergeStmt,
			*CreateTableStmt, *CreateIndexStmt, *RefreshMatViewStmt:
			ctx = context.WithValue(ctx, snapshotWideSQLKey{}, true)
		case *CreateViewStmt:
			if stmt.Materialized {
				ctx = context.WithValue(ctx, snapshotWideSQLKey{}, true)
			}
		}
	}
	if err := e.validateCurrentCatalog(ctx); err != nil {
		return execResult{}, err
	}
	if e.retained != nil {
		if _, ok := ps.Stmt.(*SelectStmt); !ok {
			return execResult{}, errorf(adbc.StatusNotImplemented, "retained execution requires one SELECT")
		}
		defer func() {
			if budgetErr := e.retained.budgetError(); budgetErr != nil {
				res = execResult{}
				err = budgetErr
			}
			if cause := cancelled(ctx); cause != nil {
				res = execResult{}
				err = cause
			}
		}()
	}
	e.cache = newExecCache()
	// Tables read while their rows were being moved are checked once the
	// statement is done (see rekey.go), or its stream has ended.
	cache := e.cache
	defer func() {
		if err == nil && res.stream == nil {
			err = e.store.checkReads(ctx, cache.loaded)
		}
	}()
	e.params, e.paramTypes = params, paramTypes
	e.returning = nil
	e.readZone()
	if e.now.IsZero() {
		e.now = time.Now().UTC()
	}
	if so != nil && so.required {
		sel, ok := ps.Stmt.(*SelectStmt)
		if !ok {
			return execResult{}, errorf(adbc.StatusNotImplemented, "stream_required accepts only incremental SELECT plans")
		}
		if err := e.requireIncrementalSelect(ctx, sel); err != nil {
			return execResult{}, err
		}
	}
	e.dmlSnapshots = nil
	e.dmlRunning = nil
	defer func() { e.dmlSnapshots = nil; e.dmlRunning = nil }()
	if modified, prepErr := e.prepareDMLCTEs(ctx, ps.Stmt); prepErr != nil {
		return execResult{}, prepErr
	} else if modified {
		so = nil
	}
	switch st := ps.Stmt.(type) {
	case *DropPartitionResultStmt:
		if st.Snapshot {
			return execResult{}, errorf(adbc.StatusInvalidState, "partition snapshots require a managed snapshot catalog")
		}
		store, err := newRetainedStore(e.store.redis(ctx), e.partitionNamespace, defaultRetainedLimits())
		if err != nil {
			return execResult{}, err
		}
		return execResult{affected: 0}, store.revoke(ctx, st.JobID, "")
	case *SelectStmt:
		if so != nil && so.required {
			ctx = context.WithValue(ctx, streamDistinctPlanKey{}, true)
		}
		plan, err := e.planSelect(ctx, st, paramTypes)
		if err != nil {
			return execResult{}, err
		}
		e.declareNumericResult(plan)
		if so != nil && (plan.streamable() || so.required && plan.distinctStreamable()) {
			return e.streamSelect(ctx, plan, params, so)
		}
		if so != nil && plan.setop != nil && plan.unionStreamable() {
			if res, handled, err := e.streamUnionAll(ctx, plan, params, so); handled || err != nil {
				return res, err
			}
		}
		if so != nil && so.required && !plan.noRows {
			return execResult{}, errorf(adbc.StatusNotImplemented, "stream_required rejects a blocking or materializing plan")
		}
		rows, err := e.runSelect(ctx, plan, params)
		if err != nil {
			return execResult{}, err
		}
		// Cancelled at the end, or in a loop that doesn't check.
		if err := cancelled(ctx); err != nil {
			return execResult{}, err
		}
		return e.fitResult(execResult{isQuery: true, cols: plan.columns(), rows: rows, affected: int64(len(rows))}, nil)
	case *InsertStmt:
		return e.fitResult(e.dmlResult(e.runInsert(ctx, st, params)))
	case *UpdateStmt:
		return e.fitResult(e.dmlResult(e.runUpdate(ctx, st, params)))
	case *DeleteStmt:
		return e.fitResult(e.dmlResult(e.runDelete(ctx, st, params)))
	case *MergeStmt:
		return e.fitResult(e.dmlResult(e.runMerge(ctx, st, params)))
	case *SequenceStmt:
		return execResult{affected: -1}, e.runSequence(ctx, st)
	case *CreateIndexStmt:
		return execResult{affected: -1}, e.runCreateIndex(ctx, st)
	case *DropIndexStmt:
		return execResult{affected: -1}, e.runDropIndex(ctx, st)
	case *CreateTableStmt:
		if len(st.Options) > 0 {
			return execResult{}, stateErrorf(stateFeatureNotSupported, "CREATE TABLE … WITH (…) storage parameters are supported only for live tables")
		}
		if st.AsSelect != nil {
			n, err := e.runCreateTableAs(ctx, st)
			return execResult{affected: n}, err
		}
		return execResult{affected: -1}, e.runCreateTable(ctx, st)
	case *DropTableStmt:
		return execResult{affected: -1}, e.runDropObjects(ctx, append([]TableName{st.Table}, st.Tables...), st.IfExists, false)
	case *AlterTableStmt:
		return execResult{affected: -1}, e.runAlter(ctx, st)
	case *RefreshMatViewStmt:
		n, err := e.runRefreshMatView(ctx, st)
		return execResult{affected: n}, err
	case *DropMatViewStmt:
		return execResult{affected: -1}, e.runDropMatView(ctx, st)
	case *RenameMatViewStmt:
		return execResult{affected: -1}, e.runRenameMatView(ctx, st)
	case *CreateViewStmt:
		if st.Materialized {
			if ps.NumParams > 0 {
				return execResult{}, stateErrorf(stateInvalidParameter, "materialized views cannot contain parameters")
			}
			n, err := e.runCreateMatView(ctx, st)
			return execResult{affected: n}, err
		}
		return execResult{affected: -1}, e.runCreateView(ctx, st, ps.NumParams)
	case *DropViewStmt:
		return execResult{affected: -1}, e.runDropObjects(ctx, append([]TableName{st.Name}, st.Names...), st.IfExists, true)
	case *CreateCatalogStmt:
		return execResult{affected: -1}, e.store.createCatalog(ctx, st.Name, st.IfNotExists)
	case *DropCatalogStmt:
		if st.Name == e.currentCatalog() {
			return execResult{}, errorf(adbc.StatusInvalidState, "cannot drop the current catalog")
		}
		return execResult{affected: -1}, e.store.dropCatalog(ctx, st.Name, st.IfExists, st.Cascade)
	case *CreateSchemaStmt:
		if e.store.schemaOwnershipLive {
			return execResult{}, errorf(adbc.StatusNotImplemented, "%s=live requires %s=true on a statement-snapshot connection in the redis catalog", OptionStringSchemaOwnership, OptionStringLiveTables)
		}
		// createSchema refuses pg_ names, including pg_catalog and pg_temp.
		if e.currentCatalog() != catalogName && (st.Name == liveSchema || st.Name == foreignSchema || st.Name == infoSchema) {
			return execResult{}, errorf(adbc.StatusInvalidArgument, "reserved schema name")
		}
		if err := validateLogicalSchema(st.Name); err != nil {
			return execResult{}, err
		}
		return execResult{affected: -1}, e.store.createSchema(ctx, catalogSchema(e.currentCatalog(), st.Name), st.IfNotExists)
	case *DropSchemaStmt:
		if err := validateLogicalSchema(st.Name); err != nil {
			return execResult{}, err
		}
		return execResult{affected: -1}, e.store.dropSchema(ctx, catalogSchema(e.currentCatalog(), st.Name), st.IfExists, st.Cascade)
	case *AlterSchemaStmt:
		return execResult{}, e.alterSchemaUnsupported(ctx, st)
	case *TruncateStmt:
		return execResult{affected: -1}, e.runTruncate(ctx, st)
	case *CommentStmt:
		return execResult{affected: -1}, e.runComment(ctx, st)
	case *PrivilegeStmt:
		return execResult{affected: -1}, e.runPrivilege(ctx, st)
	case *TransactionStmt, *SetStmt, *ShowStmt:
		return e.runSession(ctx, ps.Stmt)
	}
	return execResult{}, errorf(adbc.StatusNotImplemented, "unsupported statement %T", ps.Stmt)
}

// fitResult converts a query result's values to their columns' types in
// the session time zone, where a value's type differs from its column's (a
// CASE or COALESCE branch, such as a TIMESTAMP in a TIMESTAMP WITH TIME
// ZONE column, or a timestamp in a text one). In UTC the conversion to
// Arrow values (buildRecord) does the same.
func (e *executor) fitResult(res execResult, err error) (execResult, error) {
	if err != nil || !res.isQuery {
		return res, err
	}
	// RETURNING columns with adbc.redis.unconstrained_numeric; a SELECT's
	// plan already has the declared type.
	if err := e.declareNumericRows(&res); err != nil {
		return execResult{}, err
	}
	// A cached plan retains declared types; resolving one execution's values
	// must not freeze its scale for another bound parameter row.
	if res.declaredCols == nil {
		res.declaredCols = res.cols
	}
	res.cols = append([]resultColumn(nil), res.cols...)
	resolveNumericColumns(res.cols, res.rows)
	z := e.zone()
	for _, row := range res.rows {
		if err := fitRow(row, res.cols, z); err != nil {
			return execResult{}, err
		}
	}
	return res, nil
}

// fitRow is fitResult for one row.
func fitRow(row []Value, cols []resultColumn, z tzZone) error {
	if z.isUTC() {
		return nil
	}
	for j, v := range row {
		if j < len(cols) && !v.Null && v.T != cols[j].Type {
			cv, err := coerceIn(v, cols[j].Type, z)
			if err != nil {
				return invalidArg(err)
			}
			row[j] = cv
		}
	}
	return nil
}

// runSession runs transaction control, SET and SHOW (session.go).
func (e *executor) runSession(ctx context.Context, st Stmt) (execResult, error) {
	if e.sess == nil {
		// An executor made without a connection (tests).
		e.sess = newSession(e.schema)
	}
	defer e.readZone() // a SET, or the end of a transaction, may change it
	switch st := st.(type) {
	case *TransactionStmt:
		handle, err := e.runTransaction(ctx, st)
		if isGroupUndoHandle(handle) {
			return execResult{affected: -1, isQuery: true,
				cols: groupUndoColumns(),
				rows: [][]Value{{stringValue(handle)}}}, err
		}
		return execResult{affected: -1}, err
	case *SetStmt:
		return execResult{affected: -1}, e.runSet(st)
	case *ShowStmt:
		return e.runShow(st)
	}
	return execResult{}, errorf(adbc.StatusNotImplemented, "unsupported statement %T", st)
}

// ---- DDL ----

// runTruncate empties the tables, all of them or none (truncateTables). A
// table named twice is emptied once.
func (e *executor) runTruncate(ctx context.Context, st *TruncateStmt) error {
	var metas []*tableMeta
	seen := map[string]bool{}
	for _, t := range st.Tables {
		schema, name, err := e.resolveCatalogTable(ctx, t)
		if err != nil {
			return err
		}
		if isInfoSchema(schema) {
			return infoSchemaReadOnly()
		}
		if isView, err := e.store.viewExists(ctx, schema, name); err != nil {
			return err
		} else if isView {
			return errorf(adbc.StatusInvalidArgument, "cannot truncate %q.%q: it is a view", displaySchema(schema), name)
		}
		meta, err := e.store.getTable(ctx, schema, name)
		if err != nil {
			return err
		}
		if meta.Unmanaged {
			return unmanagedUnsupported("TRUNCATE")
		}
		if meta.MaterializedSQL != "" {
			return matViewWriteError(meta)
		}
		if key := metaKey(schema, name); !seen[key] {
			seen[key] = true
			metas = append(metas, meta)
		}
	}
	if slices.ContainsFunc(metas, func(m *tableMeta) bool { return m.Adopted }) && e.truncateAdopted {
		for _, m := range metas {
			if !m.Adopted {
				return errorf(adbc.StatusNotImplemented, "TRUNCATE cannot mix adopted and managed tables")
			}
			if !m.KeyRows {
				return errAdoptedByRowID(m)
			}
			if err := e.store.checkKeys(ctx, m, true); err != nil {
				return err
			}
		}
		for _, m := range metas {
			if err := e.store.truncateAdoptedRows(ctx, m); err != nil {
				return err
			}
		}
		return nil
	}
	if err := e.store.truncateTables(ctx, metas, st.RestartIdentity); err != nil {
		return err
	}
	if st.RestartIdentity {
		return e.restartOwnedSequences(ctx, metas)
	}
	return nil
}

func (e *executor) runCreateTable(ctx context.Context, st *CreateTableStmt) error {
	schema, name, err := e.resolveCreate(ctx, st.Table, st.Temporary)
	if err != nil {
		return err
	}
	if exists, err := e.store.tableExists(ctx, schema, name); err != nil {
		return err
	} else if exists && st.IfNotExists {
		return nil
	}
	defs, created, err := e.autoColumns(ctx, schema, name, st.Columns)
	keep := false
	defer func() {
		if !keep {
			for _, n := range created {
				_ = e.mutateSequence(context.WithoutCancel(ctx), n.Schema, n.Name, func(*sequenceMeta) error { return nil }, true, true)
			}
		}
	}()
	if err != nil {
		return err
	}
	meta := &tableMeta{DeclarationEpoch: snapshotID(), Schema: schema, Name: name, Comment: st.Comment}
	noIndex := map[string]bool{}
	for _, c := range defs {
		col := columnMeta{Identity: c.Identity, Sequence: c.Sequence, Name: c.Name, Type: c.Type, Nullable: !c.NotNull, Comment: c.Comment}
		if c.Default != nil {
			if col.Default, err = e.checkDefault(ctx, c); err != nil {
				return err
			}
		}
		meta.Columns = append(meta.Columns, col)
		if c.NoIndex {
			noIndex[c.Name] = true
		}
	}
	if err := meta.applyIndexPolicy(nil, noIndex); err != nil {
		return err
	}
	err = definePrimaryKey(meta, st.PrimaryKeys, func() (err error) {
		meta.Checks, err = e.defineChecks(ctx, meta, st.Checks)
		return err
	})
	if err != nil {
		return err
	}
	refs, err := e.declarationReferences(ctx, meta, st.Declarations)
	if err != nil {
		return err
	}
	if err = addDeclarations(meta, st.Declarations, refs, nil); err != nil {
		return err
	}
	keep, err = e.store.createTable(ctx, meta, st.IfNotExists)
	if err == nil && keep {
		for _, c := range meta.Columns {
			if c.Sequence.Name != "" {
				if err = e.mutateSequence(ctx, c.Sequence.Schema, c.Sequence.Name, func(seq *sequenceMeta) error { seq.OwnerOID = tableOID(meta); seq.OwnerField = c.field(); return nil }, false, false); err != nil {
					return err
				}
			}
		}
	}
	return err
}

// runCreateTableAs implements CREATE TABLE … AS SELECT: the table's columns
// take the names and types of the query's result, and the result rows are
// inserted. It returns the number of rows inserted.
func (e *executor) runCreateTableAs(ctx context.Context, st *CreateTableStmt) (int64, error) {
	schema, name, err := e.resolveCreate(ctx, st.Table, st.Temporary)
	if err != nil {
		return 0, err
	}
	if st.IfNotExists {
		exists, err := e.store.tableExists(ctx, schema, name)
		if err != nil || exists {
			return 0, err
		}
	}
	plan, err := e.planSelect(ctx, st.AsSelect, nil)
	if err != nil {
		return 0, err
	}
	if err := checkStorableColumns(plan.columns()); err != nil {
		return 0, err
	}
	rows, err := e.runSelect(ctx, plan, nil)
	if err != nil {
		return 0, err
	}
	meta := &tableMeta{DeclarationEpoch: snapshotID(), Schema: schema, Name: name}
	cols := plan.columns()
	resolveNumericColumns(cols, rows)
	for j, c := range cols {
		t := c.Type
		if t.Kind == KindNull {
			t = typeString // SELECT NULL AS x: no type information
		}
		if t.Kind == KindString && t.Length > 0 && !fitsLength(rows, j, t) {
			// The query's values fit their type's length; should one not,
			// the column gets none rather than hold it.
			t = t.withoutTypmod()
		}
		meta.Columns = append(meta.Columns, columnMeta{Name: c.Name, Type: t, Nullable: true})
	}
	if err := meta.applyIndexPolicy(nil, nil); err != nil {
		return 0, err
	}
	if _, err := e.store.createTable(ctx, meta, st.IfNotExists); err != nil {
		return 0, err
	}
	coerced := make([][]Value, len(rows))
	for i, row := range rows {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		out := make([]Value, len(row))
		for j, v := range row {
			cv, err := coerceIn(v, meta.Columns[j].Type, e.zone())
			if err != nil {
				return 0, columnErr(meta.Columns[j].Name, err)
			}
			out[j] = cv
		}
		coerced[i] = out
	}
	return e.store.insertRows(ctx, meta, coerced)
}

// fitsLength reports whether column j of rows holds only values that a
// column of type t takes unchanged.
func fitsLength(rows [][]Value, j int, t ColType) bool {
	for _, row := range rows {
		cv, err := Coerce(row[j], t)
		if err != nil {
			return false
		}
		if fv, err := fitLength(t, cv); err != nil || fv.S != cv.S {
			return false
		}
	}
	return true
}

// replaceAliases rewrites the references to SELECT aliases in a GROUP BY,
// HAVING or QUALIFY expression into the aliased expressions (which Postgres
// doesn't do): a bare name that no FROM item of the query has (fromColumns),
// so an input column comes first, also in a join, and an enclosing query's
// column comes after. A name two FROM items have may be an alias's too: the
// driver keeps both columns of JOIN … USING (k), which Postgres merges. The
// name is read as written, which binding doesn't change.
func (e *executor) replaceAliases(expr Expr, aliases map[string]Expr) Expr {
	switch x := expr.(type) {
	case *ColumnRef:
		if x.Qualifier != "" || e.fromColumns(x.writtenName()) == 1 {
			return x
		}
		if a, ok := aliases[x.writtenName()]; ok {
			return a
		}
		return x
	case *Unary:
		return &Unary{Op: x.Op, X: e.replaceAliases(x.X, aliases)}
	case *Binary:
		return &Binary{Op: x.Op, L: e.replaceAliases(x.L, aliases), R: e.replaceAliases(x.R, aliases), nested: x.nested}
	case *IsNull:
		return &IsNull{X: e.replaceAliases(x.X, aliases), Not: x.Not, field: x.field}
	case *RowExpr:
		r := *x
		r.Items = make([]Expr, len(x.Items))
		for i, it := range x.Items {
			r.Items[i] = e.replaceAliases(it, aliases)
		}
		return &r
	case *FieldSelect:
		return &FieldSelect{X: e.replaceAliases(x.X, aliases), Name: x.Name, Index: x.Index}
	case *Cast:
		return &Cast{X: e.replaceAliases(x.X, aliases), T: x.T, OnError: e.replaceAliases(x.OnError, aliases)}
	case *Func:
		if aggregateFuncs[x.Name] {
			return x
		}
		f := *x
		f.Args = make([]Expr, len(x.Args))
		for i, a := range x.Args {
			f.Args[i] = e.replaceAliases(a, aliases)
		}
		return &f
	case *Case:
		c := &Case{Else: nil}
		if x.Operand != nil {
			c.Operand = e.replaceAliases(x.Operand, aliases)
		}
		for _, w := range x.Whens {
			c.Whens = append(c.Whens, WhenClause{When: e.replaceAliases(w.When, aliases), Then: e.replaceAliases(w.Then, aliases)})
		}
		if x.Else != nil {
			c.Else = e.replaceAliases(x.Else, aliases)
		}
		return c
	}
	return expr
}

// ---- INSERT ----

func (e *executor) runInsert(ctx context.Context, st *InsertStmt, params []Value) (int64, error) {
	savedOverride := e.identityOverride
	e.identityOverride = st.Override
	defer func() { e.identityOverride = savedOverride }()
	pop, err := e.pushCTEs(st.With)
	if err != nil {
		return 0, err
	}
	defer pop()
	meta, err := e.loadTable(ctx, st.Table)
	if err != nil {
		return 0, err
	}
	if meta.MaterializedSQL != "" {
		return 0, matViewWriteError(meta)
	}
	original := meta
	meta = insertMeta(meta)
	targets, err := insertTargets(meta, st.Columns)
	if err != nil {
		return 0, err
	}
	if _, err := e.planReturning(ctx, st.Returning, []relation{tableRel(original, "")}, original, false, nil); err != nil {
		return 0, err
	}
	if st.Select != nil {
		return e.insertSelect(ctx, st, meta, targets)
	}
	values := st.Rows
	if st.DefaultValues {
		targets, values = nil, [][]Expr{nil}
	}
	env := e.newEnv(ctx, nil, params)
	defs := e.columnDefaults(ctx, meta)
	checks, err := e.tableChecks(ctx, meta)
	if err != nil {
		return 0, err
	}
	rows := make([][]Value, 0, len(values))
	for _, exprs := range values {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		if len(exprs) != len(targets) {
			return 0, errorf(adbc.StatusInvalidArgument, "INSERT has %d target columns but %d values", len(targets), len(exprs))
		}
		for j, expr := range exprs {
			if _, err := e.bindIn(ctx, expr, nil, "", "VALUES"); err != nil {
				return 0, err
			}
			if err := recordWriteError(meta.Columns[targets[j]], expr); err != nil {
				return 0, err
			}
		}
		if err := defs.planInsert(targets, exprs, false, st.Override); err != nil {
			return 0, err
		}
		row, err := insertRow(env, meta, defs, checks, targets, exprs)
		if err != nil {
			return 0, err
		}
		rows = append(rows, row)
	}
	return e.insertRows(ctx, meta, rows)
}

// insertTargets resolves an INSERT column list (all columns if empty) to
// column indexes.
func insertTargets(meta *tableMeta, cols []string) ([]int, error) {
	targets := make([]int, 0, len(meta.Columns))
	if len(cols) == 0 {
		for i, c := range meta.Columns {
			if c.Name == keyField && meta.KeyRows {
				continue
			}
			targets = append(targets, i)
		}
		return targets, nil
	}
	for _, name := range cols {
		i, ok := meta.resolve(name)
		if !ok {
			return nil, stateErrorf(stateUndefinedColumn, "column %q does not exist in table %q", name, meta.Name)
		}
		if slices.Contains(targets, i) {
			return nil, stateErrorf(stateDuplicateColumn, "column %q specified more than once", name)
		}
		targets = append(targets, i)
	}
	return targets, nil
}

// insertRow evaluates the values of one inserted row into a full row ordered
// like meta.Columns (columns not listed, or given as DEFAULT, get their
// defaults), coerced to the column types and checked against NOT NULL and
// the table's CHECK constraints.
func insertRow(env *evalEnv, meta *tableMeta, defs *columnDefaults, checks *tableChecks, targets []int, exprs []Expr) ([]Value, error) {
	row := make([]Value, len(meta.Columns))
	given := make([]bool, len(meta.Columns))
	for j, expr := range exprs {
		c := meta.Columns[targets[j]]
		if c.Identity != "" && env.exec != nil && env.exec.identityOverride == "USER" {
			continue
		}
		if _, ok := expr.(*DefaultValue); ok {
			continue
		}
		if c.Identity == "ALWAYS" && (env.exec == nil || env.exec.identityOverride != "SYSTEM") {
			return nil, identityValueError(c.Name)
		}
		v, err := env.eval(expr)
		if err != nil {
			return nil, invalidArg(err)
		}
		col := meta.Columns[targets[j]]
		cv, err := coerceIn(v, col.Type, env.zone())
		if err != nil {
			return nil, columnErr(col.Name, err)
		}
		row[targets[j]], given[targets[j]] = cv, true
	}
	if err := defs.fill(row, given); err != nil {
		return nil, err
	}
	if err := checkNewRow(meta, checks, row); err != nil {
		return nil, err
	}
	return row, nil
}

// notNullErr is Postgres's error for a NULL written to a NOT NULL column
// (not_null_violation).
func notNullErr(column, table string) error {
	return stateErrorf(stateNotNull, "null value in column %q of relation %q violates not-null constraint", column, table)
}

// checkNewRow checks a row to be inserted (ordered like meta.Columns)
// against the column lengths (cutting trailing spaces beyond them, see
// lengths.go), NOT NULL and then the table's CHECK constraints, as Postgres
// does.
func checkNewRow(meta *tableMeta, checks *tableChecks, row []Value) error {
	if err := fitLengths(meta, row); err != nil {
		return err
	}
	for i, c := range meta.Columns {
		if row[i].Null && !c.Nullable {
			return notNullErr(c.Name, meta.Name)
		}
	}
	return checks.check(row)
}

// insertSelect implements INSERT INTO … SELECT.
func (e *executor) insertSelect(ctx context.Context, st *InsertStmt, meta *tableMeta, targets []int) (int64, error) {
	plan, err := e.planSelect(ctx, st.Select, e.paramTypes)
	if err != nil {
		return 0, err
	}
	if len(plan.items) != len(targets) {
		return 0, errorf(adbc.StatusInvalidArgument, "INSERT has %d target columns but the query returns %d", len(targets), len(plan.items))
	}
	for j, it := range plan.items {
		if err := recordColumnError(meta.Columns[targets[j]], it.typ); err != nil {
			return 0, err
		}
	}
	defs := e.columnDefaults(ctx, meta)
	if err := defs.planInsert(targets, nil, true, st.Override); err != nil {
		return 0, err
	}
	results, err := e.runSelect(ctx, plan, e.params)
	if err != nil {
		return 0, err
	}
	checks, err := e.tableChecks(ctx, meta)
	if err != nil {
		return 0, err
	}
	rows := make([][]Value, len(results))
	for r, res := range results {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		row := make([]Value, len(meta.Columns))
		given := make([]bool, len(meta.Columns))
		for j, v := range res {
			col := meta.Columns[targets[j]]
			if col.Identity != "" && st.Override == "USER" {
				continue
			}
			if col.Identity == "ALWAYS" && st.Override != "SYSTEM" {
				return 0, identityValueError(col.Name)
			}
			cv, err := coerceIn(v, col.Type, e.zone())
			if err != nil {
				return 0, columnErr(col.Name, err)
			}
			row[targets[j]], given[targets[j]] = cv, true
		}
		if err := defs.fill(row, given); err != nil {
			return 0, err
		}
		if err := checkNewRow(meta, checks, row); err != nil {
			return 0, err
		}
		rows[r] = row
	}
	return e.insertRows(ctx, meta, rows)
}

// ---- SELECT ----

type planItem struct {
	expr Expr
	// name is the column's name, as Postgres gives it (colname.go): its
	// alias, or else the name of its expression. A bare name in ORDER BY
	// and DISTINCT ON matches it.
	name string
	typ  ColType
}

type planOrder struct {
	expr       Expr
	desc       bool
	nullsFirst bool // explicit NULLS FIRST
	// nullsLast is explicit NULLS LAST; DESC otherwise puts NULLs first.
	nullsLast bool
}

// nullFirst follows PostgreSQL defaults: ASC NULLS LAST, DESC NULLS FIRST.
func (o planOrder) nullFirst(other Value) bool {
	return o.nullsFirst || (o.desc && !o.nullsLast)
}

type selectPlan struct {
	sel       *SelectStmt
	meta      *tableMeta
	items     []planItem
	aggregate bool
	order     []planOrder
	// having is the HAVING predicate with output aliases resolved.
	having Expr
	// extraNeed are columns read only by correlated subqueries.
	extraNeed map[string]bool
	// setop is set for UNION / INTERSECT / EXCEPT.
	setop *setOpPlan
	// windows are the window function calls (SELECT list, ORDER BY,
	// QUALIFY); qualify is the QUALIFY predicate with aliases resolved.
	windows     []windowCall
	qualify     Expr
	boundedRank *boundedRankPlan
	// distinct removes duplicate output rows (SELECT DISTINCT). With
	// distinctOn, rows are kept per DISTINCT ON key instead: the first row
	// of each key in ORDER BY order (see runDistinct).
	distinct   bool
	distinctOn []planItem
	// grouping is set for a query with grouping sets (or GROUPING()): it
	// runs over the combined groups of its sets (see grouping.go).
	grouping *groupingPlan
	// outerAggs are the aggregates of this query that its subqueries hold
	// (see bindAggregate). It computes them with its own, into hidden
	// columns of its groups, which the subqueries read.
	outerAggs []*outerAggregate
	// noRows is set when the query returns no rows whatever the tables
	// hold (LIMIT 0, or a HAVING or QUALIFY that is never true); it then
	// reads nothing (see empty.go).
	noRows bool
	// recursive is set for the body of a recursive CTE that reads an
	// enclosing query, run as a correlated subquery (see
	// materializeRecursive); the plan has nothing else.
	recursive *recursivePlan
}

// windowed reports whether the query computes window functions (or
// filters with QUALIFY) before its ORDER BY and LIMIT.
func (p *selectPlan) windowed() bool { return len(p.windows) > 0 || p.qualify != nil }

func (p *selectPlan) columns() []resultColumn {
	cols := make([]resultColumn, len(p.items))
	for i, it := range p.items {
		cols[i] = resultColumn{Name: it.name, Type: it.typ}
	}
	return cols
}

func (e *executor) planSelect(ctx context.Context, sel *SelectStmt, paramTypes []ColType) (*selectPlan, error) {
	if e.retained != nil {
		if err := e.retained.vet(sel, 0); err != nil {
			return nil, err
		}
	}
	e.ensureCache()
	if paramTypes != nil {
		e.paramTypes = paramTypes
	}
	resolved := *sel
	resolved.GroupBy = slices.Clone(sel.GroupBy)
	sel = &resolved
	plan := &selectPlan{sel: sel}
	e.noteInlineFacts(sel)
	pop, err := e.pushCTEs(sel.With)
	if err != nil {
		return nil, err
	}
	defer pop()
	savedPush := e.ctePush
	e.ctePush = ctePushdowns(sel)
	defer func() { e.ctePush = savedPush }()
	if err := e.resolvePagination(ctx, sel); err != nil {
		return nil, err
	}
	if !e.planOnly {
		sel.LimitExpr, sel.OffsetExpr = nil, nil
	}

	// A query that returns no rows runs nothing, and one whose WHERE is never
	// true doesn't read its FROM items (see empty.go).
	plan.noRows = (sel.Limit != nil && *sel.Limit == 0) || e.neverTrue(ctx, sel.Having) || e.neverTrue(ctx, sel.Qualify)
	defer e.planningOnly(plan.noRows)()
	if sel.SetOp != nil {
		return e.planSetOp(ctx, sel, plan)
	}
	if g, ok := distinctAsGroupBy(sel); ok && ctx.Value(streamDistinctPlanKey{}) == nil {
		// SELECT DISTINCT over plain expressions is GROUP BY those
		// expressions, which the index can often compute (FT.AGGREGATE
		// GROUPBY) instead of the driver reading every row. If that plan
		// doesn't work out, plan the DISTINCT itself: its errors are the
		// ones to report.
		if gp, err := e.planSelect(ctx, g, paramTypes); err == nil && checkDistinctOrder(gp) == nil {
			return gp, nil
		}
	}
	noInput := e.neverTrue(ctx, sel.Where)
	emptyJoin := false
	if !noInput {
		var err error
		emptyJoin, err = e.earlyEmptyJoin(ctx, sel)
		if err != nil {
			return nil, err
		}
		noInput = emptyJoin
	}
	fromOnly := e.planningOnly(noInput)
	var types map[string]ColType
	var rels []relation
	var jp *joinPlan
	if len(sel.Joins) > 0 || sel.FromGroup != nil || sel.FromFunc != nil || sel.FromLateral || sel.FromColumns != nil {
		// Table functions, LATERAL items and column aliases are handled by
		// the join executor, even for a single FROM item.
		savedArrowJoin := e.arrowJoinAggregateFrom
		if sel.FromColumns != nil && arrowLeftHistogramFromShape(sel) {
			e.arrowJoinAggregateFrom = e.arrowDerivedJoinFrom(ctx, sel)
		}
		joinCtx := e.markCompactFullJoinArms(ctx, sel)
		joined, jrels, plan2, err := e.planJoin(joinCtx, sel)
		e.arrowJoinAggregateFrom = savedArrowJoin
		if err != nil {
			return nil, err
		}
		plan.meta, rels, jp = joined, jrels, plan2
		types = joined.types()
	} else {
		savedUnion := e.unionAggregateFrom
		e.unionAggregateFrom = nil
		if unionAggregateConsumer(sel) {
			e.unionAggregateFrom = sel.FromSelect
		}
		savedArrowJoin := e.arrowJoinAggregateFrom
		e.arrowJoinAggregateFrom = e.arrowDerivedJoinFrom(ctx, sel)
		savedPrefix := e.arrowPrefixAggregateFrom
		e.arrowPrefixAggregateFrom = e.segmentPrefixAggregateFrom(ctx, sel)
		rel, err := e.fromRelation(e.derivedRankDemand(e.recursiveConsumerContext(ctx, sel), sel), sel)
		e.arrowPrefixAggregateFrom = savedPrefix
		e.arrowJoinAggregateFrom = savedArrowJoin
		e.unionAggregateFrom = savedUnion
		if err != nil {
			return nil, err
		}
		if rel.meta != nil {
			plan.meta = rel.meta
			types = rel.meta.types()
			rels = []relation{rel}
		}
	}
	sc := e.pushScope(rels, "")
	defer func() {
		plan.extraNeed = sc.needs
		e.popScope()
	}()
	if jp != nil {
		if err := e.bindJoin(ctx, sel, jp); err != nil {
			return nil, err
		}
	}
	fromOnly()
	itemStart := make([]int, len(sel.Items))
	for i, it := range sel.Items {
		itemStart[i] = len(plan.items)
		if it.Star {
			if plan.meta == nil {
				if len(it.StarOf) > 0 {
					// As in Postgres, for an item only LATERAL makes visible.
					if q, err := starQual(it.StarOf); err == nil {
						if err := e.lateralEntry(q); err != nil {
							return nil, err
						}
					}
				}
				return nil, errorf(adbc.StatusInvalidArgument, "SELECT %s requires a FROM clause", it.Text)
			}
			cols, err := e.starColumns(plan.meta, rels, jp != nil, it.StarOf)
			if err != nil {
				return nil, err
			}
			for _, c := range cols {
				plan.items = append(plan.items, planItem{expr: &ColumnRef{Name: c.Name}, name: c.outputName(), typ: c.Type})
				e.noteStarRead(plan.meta, rels, c.Name)
			}
			continue
		}
		if err := e.bind(ctx, it.Expr); err != nil {
			return nil, err
		}
		t, err := inferType(it.Expr, types, e.paramTypes)
		if err != nil {
			return nil, invalidArg(err)
		}
		name := it.Alias
		if name == "" {
			if c, ok := it.Expr.(*ColumnRef); ok {
				// Output the column's own name, not alias.column.
				name = c.Name
				switch {
				case c.Outer > 0:
					if i := strings.LastIndex(name, "."); i >= 0 {
						name = name[i+1:]
					}
				case plan.meta != nil:
					if col, ok := plan.meta.column(c.Name); ok {
						name = col.outputName()
					}
				}
			} else {
				name = figureColname(it.Expr) // also "row", and f1 for (r).f1
			}
		}
		plan.items = append(plan.items, planItem{expr: it.Expr, name: name, typ: t})
		if isAggregate(it.Expr) {
			plan.aggregate = true
		}
	}
	if len(sel.GroupBy) > 0 {
		plan.aggregate = true
		sc.aggClause = "GROUP BY"
		aliases := map[string]Expr{}
		for i, it := range sel.Items {
			if !it.Star && it.Alias != "" {
				aliases[it.Alias] = plan.items[itemStart[i]].expr
			}
		}
		if sel.writtenGroupBy == nil {
			sel.writtenGroupBy = slices.Clone(sel.GroupBy)
		}
		for i, g := range sel.writtenGroupBy {
			// GROUP BY <ordinal> or <output column name>
			if lit, ok := g.(*Literal); ok && lit.V.T.Kind.isInteger() && !lit.V.Null {
				n := int(lit.V.I)
				if n < 1 || n > len(plan.items) {
					return nil, errorf(adbc.StatusInvalidArgument, "GROUP BY position %d is out of range", n)
				}
				g = plan.items[n-1].expr
			} else if c, ok := g.(*ColumnRef); ok && c.Qualifier == "" {
				// As in Postgres, a bare name is an input column's before it
				// is an output column's (unlike in ORDER BY), also one named
				// by its expression (colname.go): GROUP BY upper after SELECT
				// upper(v) groups by upper(v). Only this query's FROM items
				// count, not an enclosing query's. A name two of them have
				// may be an output column's too: the driver keeps both
				// columns of JOIN … USING (k), which Postgres merges.
				if e.fromColumns(c.writtenName()) != 1 {
					it, err := findOutputColumn(plan.items, c.writtenName(), "GROUP BY")
					if err != nil {
						return nil, err
					}
					if it != nil {
						g = it.expr
					}
				}
			} else {
				// The driver also reads aliases in an expression (GROUP BY
				// lower(u)), which Postgres doesn't.
				g = e.replaceAliases(g, aliases)
			}
			if err := e.bind(ctx, g); err != nil {
				return nil, err
			}
			if containsWindow(g) {
				return nil, errorf(adbc.StatusInvalidArgument, "window functions are not allowed in GROUP BY")
			}
			sel.GroupBy[i] = g
		}
	}
	sc.aggClause = ""
	if sel.Having != nil {
		plan.aggregate = true
		aliases := map[string]Expr{}
		for i, it := range sel.Items {
			if !it.Star && it.Alias != "" {
				aliases[it.Alias] = plan.items[itemStart[i]].expr
			}
		}
		having := e.replaceAliases(sel.Having, aliases)
		if err := e.bind(ctx, having); err != nil {
			return nil, err
		}
		if err := e.conditionTypeError(having, "HAVING"); err != nil {
			return nil, err
		}
		if containsWindow(having) {
			return nil, errorf(adbc.StatusInvalidArgument, "window functions are not allowed in HAVING")
		}
		plan.having = having
	}
	if sel.Where != nil {
		if containsWindow(sel.Where) {
			return nil, errorf(adbc.StatusInvalidArgument, "window functions are not allowed in WHERE; filter on them with QUALIFY or in an outer query")
		}
		restore := e.planningOnly(noInput)
		sc.aggClause = "WHERE"
		bindCtx := ctx
		rank := e.arrowRankMembershipProof(ctx, plan)
		if rank != nil {
			bindCtx = context.WithValue(ctx, arrowRankMembershipContextKey{}, rank)
		}
		err := e.bind(bindCtx, sel.Where)
		sc.aggClause = ""
		restore()
		if err == nil {
			err = e.conditionTypeError(sel.Where, "WHERE")
		}
		if err != nil {
			return nil, err
		}
		if rank != nil && rank.deferred {
			sel.Where = rank.replacement()
			if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
				metrics.managedIdenticalRankMemberships.Add(1)
			}
		}
		linkSemiSiblings(sel.Where)
	}
	if emptyJoin {
		// Bind the original predicates above so an empty input still has the
		// statement's normal schema and reports invalid references and types.
		sel.Where = &Literal{V: boolValue(false)}
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.earlyEmptyJoins.Add(1)
		}
	}
	if jp != nil {
		jp.reduceOuterJoins(sel.Where)
		jp.planPushdown(ctx, sel.Where)
	}
	for _, o := range sel.OrderBy {
		expr := o.Expr
		// ORDER BY <ordinal>
		if lit, ok := expr.(*Literal); ok && lit.V.T.Kind.isInteger() && !lit.V.Null {
			n := int(lit.V.I)
			if n < 1 || n > len(plan.items) {
				return nil, errorf(adbc.StatusInvalidArgument, "ORDER BY position %d is out of range", n)
			}
			plan.order = append(plan.order, planOrder{expr: plan.items[n-1].expr, desc: o.Desc, nullsFirst: o.Nulls == NullsFirst, nullsLast: o.Nulls == NullsLast})
			continue
		}
		// ORDER BY <output column name>: as in Postgres, a bare name is an
		// output column's before it is an input column's, also when the
		// output column is named by its expression (colname.go): ORDER BY v
		// after SELECT CAST(v AS VARCHAR) sorts the text.
		if c, ok := expr.(*ColumnRef); ok && c.Qualifier == "" {
			it, err := findOutputColumn(plan.items, c.writtenName(), "ORDER BY")
			if err != nil {
				return nil, err
			}
			if it != nil {
				plan.order = append(plan.order, planOrder{expr: it.expr, desc: o.Desc, nullsFirst: o.Nulls == NullsFirst, nullsLast: o.Nulls == NullsLast})
				continue
			}
		}
		if err := e.bind(ctx, expr); err != nil {
			return nil, err
		}
		plan.order = append(plan.order, planOrder{expr: expr, desc: o.Desc, nullsFirst: o.Nulls == NullsFirst, nullsLast: o.Nulls == NullsLast})
	}
	if sel.Qualify != nil {
		// QUALIFY filters after window functions; like HAVING, it may use
		// output aliases (QUALIFY rn = 1).
		aliases := map[string]Expr{}
		for i, it := range sel.Items {
			if !it.Star && it.Alias != "" {
				aliases[it.Alias] = plan.items[itemStart[i]].expr
			}
		}
		qualify := e.replaceAliases(sel.Qualify, aliases)
		if err := e.bind(ctx, qualify); err != nil {
			return nil, err
		}
		if err := e.conditionTypeError(qualify, "QUALIFY"); err != nil {
			return nil, err
		}
		if isAggregate(qualify) {
			plan.aggregate = true
		}
		plan.qualify = qualify
	}
	// The WINDOW clause's definitions are bound even if no call uses them,
	// as in Postgres (those that are used were bound with their calls).
	for _, nw := range sel.Windows {
		for _, x := range windowSpecExprs(nw.Spec) {
			if err := e.bind(ctx, x); err != nil {
				return nil, err
			}
		}
	}
	if err := e.planWindows(plan, types); err != nil {
		return nil, err
	}
	if sel.Distinct {
		if err := e.planDistinct(ctx, plan, types); err != nil {
			return nil, err
		}
	}
	// The aggregates its subqueries hold make it an aggregate query.
	if plan.outerAggs = sc.outerAggs; len(plan.outerAggs) > 0 {
		plan.aggregate = true
	}
	if err := e.checkJSONPlanComparisons(plan, types); err != nil {
		return nil, err
	}
	if sel.GroupingSets != nil || usesGrouping(sel) {
		return e.planGroupingSets(plan, types)
	}
	if plan.aggregate {
		if err := checkGroupedSubqueries(plan); err != nil {
			return nil, err
		}
	}
	e.registerScalarCohorts(ctx, plan)
	return plan, nil
}

// starQual is the qualifier of rel.*, written as the names qual.
func starQual(qual []string) (qualName, error) {
	if len(qual) > 3 {
		return qualName{}, errorf(adbc.StatusInvalidArgument, "improper qualified name (too many dotted names): %s.*", strings.Join(qual, "."))
	}
	q := qualName{name: qual[len(qual)-1]}
	if len(qual) >= 2 {
		q.schema = qual[len(qual)-2]
	}
	if len(qual) == 3 {
		q.catalog = qual[0]
	}
	return q, q.checkCatalog("*")
}

// starColumns returns the columns `*` or `rel.*` expands to, where rels are
// the innermost scope's. The qualifier of rel.* names an item as a column's
// does (see names); in a join, the star is that item's columns (named
// alias.column in the joined relation), otherwise the one FROM item's.
func (e *executor) starColumns(meta *tableMeta, rels []relation, joined bool, qual []string) ([]columnMeta, error) {
	if len(qual) == 0 {
		if meta.join != nil && meta.join.star != nil {
			// NATURAL JOIN: merged columns first (see planNatural).
			return meta.join.star, nil
		}
		return meta.Columns, nil
	}
	q, err := starQual(qual)
	if err != nil {
		return nil, err
	}
	var match *relation
	for i := range rels {
		if !e.names(q, rels[i]) {
			continue
		}
		if match != nil {
			return nil, errorf(adbc.StatusInvalidArgument, "table reference %q is ambiguous", q.name)
		}
		match = &rels[i]
	}
	if match == nil {
		return nil, e.missingFromEntry(q)
	}
	if !joined {
		return meta.Columns, nil
	}
	var cols []columnMeta
	for _, c := range match.meta.Columns {
		c.label = c.outputName()
		c.Name = match.columnKey(c.Name)
		cols = append(cols, c)
	}
	return cols, nil
}

// noteStarRead tells colReads (see noteRead) about a column that * selects
// from meta, the FROM clause's relation: a stored table's, or with joins,
// that of the item whose prefix the column has, or every item with a column
// of that name for a column that a NATURAL or USING join merges.
func (e *executor) noteStarRead(meta *tableMeta, rels []relation, name string) {
	if e.cache == nil || e.cache.colReads == nil {
		return
	}
	if meta.join == nil {
		e.noteRead(meta, name)
		return
	}
	found := false
	for _, rel := range rels {
		if rel.prefix != "" && strings.HasPrefix(name, rel.prefix) {
			e.noteRead(rel.meta, strings.TrimPrefix(name, rel.prefix))
			found = true
		}
	}
	if !found {
		for _, rel := range rels {
			if c, ok := rel.meta.column(name); ok {
				e.noteRead(rel.meta, c.Name)
			}
		}
	}
}

// distinctAsGroupBy rewrites SELECT DISTINCT over plain expressions (no
// aggregates, windows, stars, subqueries or RANDOM()) as GROUP BY them.
func distinctAsGroupBy(sel *SelectStmt) (*SelectStmt, bool) {
	if !sel.Distinct || len(sel.DistinctOn) > 0 || len(sel.GroupBy) > 0 || sel.GroupingSets != nil || sel.Having != nil ||
		len(sel.Windows) > 0 || sel.Qualify != nil {
		return nil, false
	}
	g := *sel
	g.Distinct, g.With, g.GroupBy = false, nil, nil
	for _, it := range sel.Items {
		if it.Star || isAggregate(it.Expr) || containsWindow(it.Expr) || hasVolatile(it.Expr) || containsSubquery(it.Expr) {
			return nil, false
		}
		g.GroupBy = append(g.GroupBy, it.Expr)
	}
	for _, o := range sel.OrderBy {
		if containsWindow(o.Expr) {
			return nil, false
		}
	}
	return &g, true
}

// checkDistinctOrder enforces Postgres's rule that with SELECT DISTINCT
// every ORDER BY expression appears in the select list (the duplicates
// removed would otherwise make the order ambiguous).
func checkDistinctOrder(plan *selectPlan) error {
	for _, o := range plan.order {
		found := false
		for _, it := range plan.items {
			if exprEqual(it.expr, o.expr) {
				found = true
				break
			}
		}
		if !found {
			return errorf(adbc.StatusInvalidArgument, "for SELECT DISTINCT, ORDER BY expressions must appear in select list")
		}
	}
	return nil
}

// planDistinct plans SELECT DISTINCT and DISTINCT ON (…). DISTINCT ON
// expressions may be output positions or names, like ORDER BY, and must
// match the leading ORDER BY expressions (as in Postgres), so the row kept
// for each key is the first in ORDER BY order.
func (e *executor) planDistinct(ctx context.Context, plan *selectPlan, types map[string]ColType) error {
	sel := plan.sel
	plan.distinct = true
	if len(sel.DistinctOn) == 0 {
		return checkDistinctOrder(plan)
	}
	for _, x := range sel.DistinctOn {
		expr := x
		if lit, ok := x.(*Literal); ok && lit.V.T.Kind.isInteger() && !lit.V.Null {
			n := int(lit.V.I)
			if n < 1 || n > len(plan.items) {
				return errorf(adbc.StatusInvalidArgument, "DISTINCT ON position %d is out of range", n)
			}
			expr = plan.items[n-1].expr
		} else if c, ok := x.(*ColumnRef); ok && c.Qualifier == "" {
			it, err := findOutputColumn(plan.items, c.writtenName(), "DISTINCT ON")
			if err != nil {
				return err
			}
			if it != nil {
				expr = it.expr
			}
		}
		if expr == x {
			if containsWindow(x) {
				return errorf(adbc.StatusInvalidArgument, "window functions are not allowed in DISTINCT ON")
			}
			if err := e.bind(ctx, x); err != nil {
				return err
			}
			if isAggregate(x) {
				plan.aggregate = true
			}
		}
		t, err := inferType(expr, types, e.paramTypes)
		if err != nil {
			return invalidArg(err)
		}
		plan.distinctOn = append(plan.distinctOn, planItem{expr: expr, name: "__distinct_on", typ: t})
	}
	matched := make([]bool, len(plan.distinctOn))
	left := len(plan.distinctOn)
	for _, o := range plan.order {
		if left == 0 {
			break
		}
		found := false
		for i, d := range plan.distinctOn {
			if exprEqual(d.expr, o.expr) {
				found = true
				if !matched[i] {
					matched[i] = true
					left--
				}
			}
		}
		if !found {
			return errorf(adbc.StatusInvalidArgument, "SELECT DISTINCT ON expressions must match initial ORDER BY expressions")
		}
	}
	return nil
}

func applyLimit[T any](rows []T, offset, limit *int64) []T {
	if offset != nil {
		if *offset >= int64(len(rows)) {
			return rows[:0]
		}
		rows = rows[*offset:]
	}
	if limit != nil && *limit < int64(len(rows)) {
		rows = rows[:*limit]
	}
	return rows
}

// lessKeys orders rows by sort keys; NULLs sort last in either direction,
// matching RediSearch SORTBY, unless the keys say otherwise (nullFirst).
func lessKeys(a, b []Value, order []planOrder) bool {
	for i, o := range order {
		x, y := a[i], b[i]
		switch {
		case x.Null && y.Null:
			continue
		case x.Null:
			return o.nullFirst(y)
		case y.Null:
			return !o.nullFirst(x)
		}
		c, _ := compareValues(x, y)
		if c == 0 {
			continue
		}
		if o.desc {
			return c > 0
		}
		return c < 0
	}
	return false
}

func (e *executor) selectWithoutTable(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, error) {
	if plan.aggregate {
		copy := *plan
		copy.meta = &tableMeta{isMem: true, mem: []map[string]Value{{}}}
		return e.selectAggregate(ctx, &copy, params)
	}
	if plan.noRows || e.neverTrue(ctx, plan.sel.Where) {
		// Nothing to compute: its subqueries were only planned (see
		// empty.go).
		return nil, nil
	}
	env := e.newEnv(ctx, nil, params)
	if plan.sel.Where != nil {
		ok, err := env.eval(plan.sel.Where)
		if err != nil {
			return nil, invalidArg(err)
		}
		if b, valid := truthy(ok); !valid || !b {
			return nil, nil
		}
	}
	if plan.windowed() {
		// Windows over the single row.
		keep, err := e.applyWindows(env, plan, 1, func(int) {})
		if err != nil || len(keep) == 0 {
			return nil, err
		}
	}
	rows, err := evalExpandedItems(env, plan.items)
	if err != nil {
		return nil, err
	}
	if plan.hasSetReturning() && len(plan.order) > 0 {
		keys, err := expandedOrderKeys(env, plan, rows)
		if err != nil {
			return nil, err
		}
		rows, err = sortExpandedRows(ctx, rows, keys, plan.order)
		if err != nil {
			return nil, err
		}
	}
	return applyLimit(rows, plan.sel.Offset, plan.sel.Limit), nil
}

// ---- aggregates ----

// accumulator reduces one aggregate call over a group: COUNT, SUM, AVG, MIN
// and MAX here, the other aggregates in ext (aggfuncs.go). addRow applies
// FILTER and DISTINCT. SUM and AVG add their values exactly (exactsum.go).
type accumulator struct {
	fn       *Func
	count    int64
	sum      *exactSum // SUM, AVG
	best     Value
	has      bool
	distinct map[string]bool
	ext      aggState
	in       []Value // input buffer (aggInput)
}

func newAccumulator(f *Func) *accumulator {
	a := &accumulator{fn: f, ext: newAggState(f)}
	if f.Name == "SUM" || f.Name == "AVG" {
		a.sum = &exactSum{}
	}
	return a
}

func (a *accumulator) add(v Value) {
	if a.fn.Star {
		a.count++
		return
	}
	if v.Null {
		return
	}
	a.count++
	switch a.fn.Name {
	case "SUM", "AVG":
		a.sum.add(v)
	case "MIN", "MAX":
		if !a.has {
			a.best, a.has = v, true
			return
		}
		// Of values that compare equal ('1 day' and '24 hours'), the last
		// one, as in Postgres (and the window frames, window.go).
		c, ok := compareValues(v, a.best)
		if ok && ((a.fn.Name == "MIN" && c <= 0) || (a.fn.Name == "MAX" && c >= 0)) {
			a.best = v
		}
	}
}

// result returns the aggregate's value; env is at the group's
// representative row (for the direct arguments of ordered-set aggregates).
func (a *accumulator) result(env *evalEnv, t ColType) (Value, error) {
	if a.ext != nil {
		return a.ext.result(env, t)
	}
	switch a.fn.Name {
	case "COUNT":
		return intValue(typeInt64, a.count), nil
	case "AVG":
		if a.count == 0 {
			return nullValue(t), nil
		}
		return a.sum.meanValue(t)
	case "SUM":
		if a.count == 0 {
			return nullValue(t), nil
		}
		return a.sum.sumValue(t)
	default:
		if !a.has {
			return nullValue(t), nil
		}
		return a.best, nil
	}
}

// aggregateCalls returns the aggregate calls a grouped query computes: those
// of its SELECT list, ORDER BY, HAVING and QUALIFY, and those its subqueries
// hold.
func (p *selectPlan) aggregateCalls() []*Func {
	var aggs []*Func
	for _, it := range p.items {
		collectAggregates(it.expr, &aggs)
	}
	for _, o := range p.order {
		collectAggregates(o.expr, &aggs)
	}
	collectAggregates(p.having, &aggs)
	collectAggregates(p.qualify, &aggs)
	for _, a := range p.outerAggs {
		aggs = append(aggs, a.fn)
	}
	return aggs
}

func collectAggregates(e Expr, out *[]*Func) {
	walkExpr(e, func(x Expr) {
		if f, ok := x.(*Func); ok && aggregateFuncs[f.Name] && !slices.Contains(*out, f) {
			*out = append(*out, f)
		}
	})
}

// ---- UPDATE / DELETE ----
//
// UPDATE, DELETE and MERGE (dml.go) first find their rows and compute and
// check every new value (casts, column types, NOT NULL, CHECK constraints),
// and only then write.
// Writes are pipelined, pipelineChunk commands per round trip, each touching
// a single row key, so they work on a cluster, where a table's rows are
// spread over hash slots. There is no transaction: if a write fails part-way
// (say the connection drops), the chunks already sent stay applied.

func (e *executor) runUpdate(ctx context.Context, st *UpdateStmt, params []Value) (int64, error) {
	pop, err := e.pushCTEs(st.With)
	if err != nil {
		return 0, err
	}
	defer pop()
	if len(st.From) > 0 {
		return e.runUpdateFrom(ctx, st, params)
	}
	// With a WHERE that is never true, no row is read, and the subqueries of
	// the statement are only planned (see empty.go).
	defer e.planningOnly(e.neverTrue(ctx, st.Where))()
	meta, err := e.loadTable(ctx, st.Table)
	if err != nil {
		return 0, err
	}
	if meta.MaterializedSQL != "" {
		return 0, matViewWriteError(meta)
	}
	name := st.Alias
	if name == "" {
		name = meta.Name
	}
	cols, err := setTargets(meta, name, st.Sets)
	if err != nil {
		return 0, err
	}
	need := map[string]bool{}
	for i, s := range st.Sets {
		needs, err := e.bindIn(ctx, s.Expr, meta, st.Alias, "UPDATE")
		if err != nil {
			return 0, err
		}
		if err := recordWriteError(meta.Columns[cols[i]], s.Expr); err != nil {
			return 0, err
		}
		columnRefs(s.Expr, need)
		maps.Copy(need, needs)
	}
	checks, err := e.tableChecks(ctx, meta)
	if err != nil {
		return 0, err
	}
	checks.need(need, "")
	ret, err := e.planReturning(ctx, st.Returning, []relation{tableRel(meta, st.Alias)}, meta, false, need)
	if err != nil {
		return 0, err
	}
	keys, rows, err := e.matchRows(ctx, meta, st.Alias, st.Where, params, need)
	if err != nil {
		return 0, err
	}
	env := e.newEnv(ctx, meta.types(), params)
	changes := make([]rowChange, len(keys))
	for r, key := range keys {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		env.row = rows[r]
		vals, err := setValues(env, meta, cols, st.Sets)
		if err != nil {
			return 0, err
		}
		if err := checks.checkChanged(rows[r], "", cols, vals); err != nil {
			return 0, err
		}
		changes[r] = newRowChange(meta, key, cols, vals)
		if err := ret.addChanged(rows[r], meta, "", cols, vals, ""); err != nil {
			return 0, err
		}
	}
	if err := e.writeUpdates(ctx, meta, changes); err != nil {
		return 0, err
	}
	return int64(len(keys)), nil
}

func (e *executor) runDelete(ctx context.Context, st *DeleteStmt, params []Value) (int64, error) {
	pop, err := e.pushCTEs(st.With)
	if err != nil {
		return 0, err
	}
	defer pop()
	if len(st.Using) > 0 {
		return e.runDeleteUsing(ctx, st, params)
	}
	defer e.planningOnly(e.neverTrue(ctx, st.Where))() // as in runUpdate
	meta, err := e.loadTable(ctx, st.Table)
	if err != nil {
		return 0, err
	}
	if meta.MaterializedSQL != "" {
		return 0, matViewWriteError(meta)
	}
	need := map[string]bool{}
	ret, err := e.planReturning(ctx, st.Returning, []relation{tableRel(meta, st.Alias)}, meta, false, need)
	if err != nil {
		return 0, err
	}
	keys, rows, err := e.matchRows(ctx, meta, st.Alias, st.Where, params, need)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		if err := ret.add(row, ""); err != nil {
			return 0, err
		}
	}
	if err := e.deleteKeys(ctx, meta, keys); err != nil {
		return 0, err
	}
	return int64(len(keys)), nil
}

// setTargets resolves the columns of a SET list in the target table. A
// qualified column (`t.col`) must name the target by its alias or name.
func setTargets(meta *tableMeta, alias string, sets []SetClause) ([]int, error) {
	cols := make([]int, len(sets))
	for i, s := range sets {
		if s.Qualifier != "" && !(s.Qualifier == alias) && !(s.Qualifier == meta.Name) {
			return nil, errorf(adbc.StatusInvalidArgument, "SET column %s.%s is not in the table being updated (%q)", s.Qualifier, s.Column, alias)
		}
		idx, ok := meta.resolve(s.Column)
		if !ok {
			return nil, stateErrorf(stateUndefinedColumn, "column %q does not exist in table %q", s.Column, meta.Name)
		}
		if meta.Columns[idx].Identity == "ALWAYS" {
			return nil, identityValueError(meta.Columns[idx].Name)
		}
		cols[i] = idx
	}
	return cols, nil
}

// setValues evaluates a SET list for the row in env: the new value of each
// target column, coerced to its type and checked against its length and
// then NOT NULL.
func setValues(env *evalEnv, meta *tableMeta, cols []int, sets []SetClause) ([]Value, error) {
	vals := make([]Value, len(sets))
	for i, s := range sets {
		col := meta.Columns[cols[i]]
		v, err := env.eval(s.Expr)
		if err != nil {
			return nil, invalidArg(err)
		}
		cv, err := coerceIn(v, col.Type, env.zone())
		if err != nil {
			return nil, columnErr(col.Name, err)
		}
		if vals[i], err = fitLength(col.Type, cv); err != nil {
			return nil, err
		}
	}
	for i, v := range vals {
		if col := meta.Columns[cols[i]]; v.Null && !col.Nullable {
			return nil, notNullErr(col.Name, meta.Name)
		}
	}
	return vals, nil
}

// rowChange is a pending update of one row HASH: fields to set (HSET) and
// the fields of columns set to NULL (HDEL).
type rowChange struct {
	key string
	set []any
	del []string
}

func newRowChange(meta *tableMeta, key string, cols []int, vals []Value) rowChange {
	ch := rowChange{key: key}
	for i, v := range vals {
		col := meta.Columns[cols[i]]
		// A row that would read the column's missing value without a field
		// is marked when it is set to NULL (see defaults.go).
		marked := col.readsMissing(meta, key)
		if v.Null {
			ch.del = append(ch.del, col.field())
			if marked {
				ch.set = append(ch.set, nullMarker(col.field()), "1")
			}
		} else {
			ch.set = append(ch.set, col.field(), col.encode(v, col.TextFormat))
			if marked {
				ch.del = append(ch.del, nullMarker(col.field()))
			}
		}
	}
	return ch
}

// writeUpdates applies row changes to a table with pipelined HSET / HDEL.
// The index follows the HASHes by itself, once the levels of the strings
// written and the columns that get a NaN are recorded (see tags.go and
// nan.go). Like every write, it is refused while a re-key moves the
// table's rows (see checkWritable in rekey.go), and it checks the table's
// keys between pipelines as writeRows does.
func (e *executor) writeUpdates(ctx context.Context, meta *tableMeta, changes []rowChange) error {
	if len(changes) == 0 {
		return nil
	}
	if err := e.store.checkWritable(ctx, meta); err != nil {
		return err
	}
	if err := e.store.preserveTextFormats(ctx, meta, changes); err != nil {
		return err
	}
	if err := e.store.raiseNeeds(ctx, meta, changeNeeds(meta, changes)); err != nil {
		return err
	}
	if meta.Unmanaged {
		return e.store.updateUnmanagedRows(ctx, meta, changes)
	}
	if meta.Live {
		return e.store.updateLiveRows(ctx, meta, changes)
	}
	if meta.SnapshotOverlay {
		return e.writeSnapshotUpdates(ctx, meta, changes)
	}
	if meta.KeyRows {
		if err := e.store.checkKeyRowsKept(ctx, meta, changes); err != nil {
			return err
		}

	}
	for start := 0; start < len(changes); start += pipelineChunk {
		if start > 0 {
			if err := e.store.checkWritten(ctx, meta); err != nil {
				return err
			}
		}
		end := min(start+pipelineChunk, len(changes))
		if meta.KeyRows {
			if err := e.store.updateKeyRows(ctx, meta, changes[start:end]); err != nil {
				return err
			}
			continue
		}
		pipe := e.store.redis(ctx).Pipeline()
		for _, ch := range changes[start:end] {
			if len(ch.set) > 0 {
				// An HSET on a row the table's DROP deleted makes a new key.
				meta.wrote.keys = append(meta.wrote.keys, ch.key)
				pipe.HSet(ctx, ch.key, ch.set...)
			}
			if len(ch.del) > 0 {
				pipe.HDel(ctx, ch.key, ch.del...)
			}
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return wrapRedis(err, "failed to update rows")
		}
		if testHookRowsWritten != nil {
			testHookRowsWritten(meta, end)
		}
	}
	if len(changes) > pipelineChunk {
		return e.store.checkKeys(ctx, meta, true)
	}
	return e.store.checkWritten(ctx, meta)
}

// deleteKeys deletes row HASHes with pipelined DELs.
func (e *executor) deleteKeys(ctx context.Context, meta *tableMeta, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	if err := e.store.checkWritable(ctx, meta); err != nil {
		return err
	}
	if meta.Unmanaged {
		return e.store.deleteUnmanagedRows(ctx, meta, keys)
	}
	if meta.Live {
		return e.store.deleteLiveKeys(ctx, meta, keys)
	}
	if meta.SnapshotOverlay {
		return e.writeSnapshotDeletes(ctx, meta, keys)
	}
	for start := 0; start < len(keys); start += pipelineChunk {
		end := min(start+pipelineChunk, len(keys))
		// One DEL per key: rows live in different hash slots.
		pipe := e.store.redis(ctx).Pipeline()
		for _, k := range keys[start:end] {
			pipe.Del(ctx, k)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return wrapRedis(err, "failed to delete rows")
		}
		if testHookRowsWritten != nil {
			testHookRowsWritten(meta, end)
		}
	}
	return e.store.checkWritten(ctx, meta)
}
