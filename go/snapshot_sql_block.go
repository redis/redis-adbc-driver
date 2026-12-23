// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

type sqlBlockWorkspace struct {
	scope   *snapshotScope
	targets map[string]sqlBlockTarget
	changed int
	frozen  bool
	forked  bool
}

type sqlBlockTarget struct {
	meta    *tableMeta
	changed bool
}

func sqlBlockWriteUnsupported() error {
	return stateErrorf(stateFeatureNotSupported, "managed transactions support ordinary SQL writes to permanent managed tables")
}

func (w *sqlBlockWorkspace) discard() {
	if w != nil {
		w.scope.store.abortSnapshot(w.scope.pin, w.scope.id)
		w.scope.pin.release()
	}
}

func (s *session) failSQLBlock() {
	if s == nil || !s.inBlock.Load() {
		return
	}
	s.blockMu.Lock()
	if !s.inBlock.Load() || s.blockBusy || s.blockFailed {
		s.blockMu.Unlock()
		return
	}
	w := s.blockWorkspace
	s.blockWorkspace = nil
	s.blockFailed = true
	keep := s.hasSQLSavepoint(w)
	s.blockMu.Unlock()
	if !keep {
		w.discard()
	}
}

func (s *session) closeSQLBlock() {
	if s == nil {
		return
	}
	s.blockMu.Lock()
	w, checkpoints := s.blockWorkspace, s.blockSavepoints
	s.blockWorkspace = nil
	s.blockSavepoints = nil
	s.blockClosed = true
	s.blockMu.Unlock()
	// An active statement owns its working copy until it exits.
	discardSQLSavepoints(checkpoints, nil, w)
}

func (e *executor) executeSQLBlock(ctx context.Context, ps ParsedStmt, params []Value, types []ColType, so *streamOpts) (res execResult, handled bool, err error) {
	s := e.sess
	s.blockMu.Lock()
	if !s.inBlock.Load() {
		s.blockMu.Unlock()
		return res, false, nil
	}
	if s.blockBusy || s.blockClosed {
		s.blockMu.Unlock()
		return res, true, errorf(adbc.StatusInvalidState, "the SQL block is busy or closed")
	}
	if s.blockFailed {
		s.blockMu.Unlock()
		return res, true, errorf(adbc.StatusInvalidState, "the SQL block failed; run ROLLBACK")
	}
	w := s.blockWorkspace
	modes := s.blockModes
	target := dmlTarget(ps.Stmt)
	_, read := ps.Stmt.(*SelectStmt)
	switch ps.Stmt.(type) {
	case *SetStmt, *ShowStmt:
		s.blockMu.Unlock()
		return res, false, nil
	case *DropPartitionResultStmt:
		if !modes.requiresManagedSources() {
			s.blockMu.Unlock()
			return res, false, nil
		}
	}
	changingCTE := false
	for _, cte := range statementWith(ps.Stmt) {
		changingCTE = changingCTE || cte.Statement != nil
	}
	s.blockStarted = true
	if read && w == nil && !changingCTE && !modes.requiresManagedSources() {
		s.blockMu.Unlock()
		return res, false, nil
	}
	checkpointed := w != nil && w.frozen && s.hasSQLSavepoint(w)
	s.blockBusy = true
	s.blockWorkspace = nil
	s.blockMu.Unlock()

	defer func() {
		s.blockMu.Lock()
		if err == nil && !s.blockClosed {
			s.blockWorkspace = w
			w = nil
		}
		s.blockFailed = err != nil
		s.blockBusy = false
		keep := s.hasSQLSavepoint(w)
		s.blockMu.Unlock()
		if !keep {
			w.discard()
		}
	}()
	if modes.readOnly() && (!read || changingCTE) {
		return res, true, readOnlyTransactionError()
	}
	if changingCTE {
		return res, true, sqlBlockWriteUnsupported()
	}
	if !read && (target == nil || snapshotOperationRequestOf(ctx) != nil || e.store == nil ||
		!e.store.snapshots || e.store.restrictedReader || len(undoReturningList(ps.Stmt)) != 0) {
		return res, true, sqlBlockWriteUnsupported()
	}
	if so != nil && so.required {
		return res, true, errorf(adbc.StatusNotImplemented, "stream_required is unavailable in a private SQL workspace")
	}
	ctx = context.WithValue(ctx, transactionModesContextKey{}, modes)
	if read && w == nil && !modes.pinnedReads() {
		res, err = e.executeSnapshot(ctx, ps, params, types, nil)
		return res, true, err
	}
	ctx, cancel := statementOperationContext(ctx, s)
	defer cancel()
	if w != nil && modes.isolation == isolationReadCommitted {
		current := w
		w, err = w.refreshReadCommitted(ctx)
		if err != nil {
			w = current
			return res, true, err
		}
		if w != current && !checkpointed {
			current.discard()
		}
	}
	if w == nil {
		w, err = e.beginSQLBlockWorkspace(ctx)
	} else if w.frozen {
		parent := w
		w, err = parent.fork(ctx)
		// RELEASE can leave a sealed workspace active after dropping its
		// last name. The fork holds its own references once it succeeds.
		if !checkpointed {
			parent.discard()
		}
	}
	if err != nil {
		return res, true, err
	}
	wctx := context.WithValue(ctx, snapshotContextKey{}, w.scope)
	if err := w.scope.pin.validLocal(wctx); err != nil {
		return res, true, err
	}
	var key string
	var staged sqlBlockTarget
	if target != nil {
		meta, err := e.snapshotWriteTarget(wctx, target)
		if _, live := err.(liveWriteRoute); live {
			return res, true, sqlBlockWriteUnsupported()
		}
		if err != nil {
			return res, true, err
		}
		if !snapshotUndoEligible(meta) {
			return res, true, sqlBlockWriteUnsupported()
		}
		key = strings.TrimPrefix(metaKey(meta.Schema, meta.Name), metaPrefix)
		staged = w.targets[key]
		if !snapshotOwns(wctx, meta.prefix()) {
			if err := e.store.prepareSnapshotTable(wctx, meta.Schema, meta.Name); err != nil {
				return res, true, err
			}
		}
		if staged.meta == nil {
			staged.meta = meta
		}
	}
	if read && modes.isolation == isolationReadCommitted {
		// A standalone read does not constrain subsequent read-committed
		// statements. Retain the dependencies collected by earlier writes.
		w.scope.metadataMu.Lock()
		dependencies := make(map[string]string, len(w.scope.metadata.reads))
		maps.Copy(dependencies, w.scope.metadata.reads)
		w.scope.metadataMu.Unlock()
		res, err = e.executeResolved(wctx, ps, params, types, nil)
		w.scope.metadataMu.Lock()
		w.scope.metadata.reads = dependencies
		w.scope.metadataMu.Unlock()
	} else {
		res, err = e.executeResolved(wctx, ps, params, types, nil)
	}
	if err == nil {
		err = w.scope.pin.valid(wctx)
	}
	if err == nil && target != nil {
		if !staged.changed && res.affected != 0 {
			staged.changed = true
			w.changed++
		}
		w.targets[key] = staged
	}
	return res, true, err
}

func (e *executor) beginSQLBlockWorkspace(ctx context.Context) (*sqlBlockWorkspace, error) {
	// Keep a renewable base reference without taking exclusive writer
	// admission. Peers can publish and the commit CAS checks dependencies.
	base, pin, err := e.store.acquireSnapshotWithLifetime(ctx, context.Background(), true)
	if err != nil {
		return nil, err
	}
	work, _, err := e.store.beginSnapshotWrite(base, pin)
	if err != nil {
		pin.release()
		return nil, err
	}
	return &sqlBlockWorkspace{scope: snapshotOf(work), targets: map[string]sqlBlockTarget{}}, nil
}

func (w *sqlBlockWorkspace) commit(ctx context.Context, s *session) (string, error) {
	if w == nil || w.changed == 0 {
		w.discard()
		return "", nil
	}
	ctx, cancel := statementOperationContext(ctx, s)
	defer cancel()
	scope := w.scope
	published := false
	defer func() {
		if published {
			scope.pin.release()
		} else {
			w.discard()
		}
	}()
	ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
	ctx = context.WithValue(ctx, transactionModesContextKey{}, s.visibleTransactionModes(false))
	var err error
	if w.frozen {
		defer scope.store.wakeSnapshotCompactor()
		err = scope.store.publishPreparedSnapshot(ctx, scope.pin, scope.id)
	} else {
		if err := w.prepareCommit(ctx); err != nil {
			return "", err
		}
		err = scope.store.publishSnapshot(ctx, scope.pin, scope.id)
	}
	if err != nil {
		if sqlState(err) == "40001" {
			if s.adbcManual.Load() {
				return "", stateErrorf("40001", "a managed snapshot dependency changed during the transaction; retry the transaction")
			}
			return "", stateErrorf("40001", "a managed snapshot dependency changed during the SQL block; retry from BEGIN")
		}
		return "", err
	}
	published = true
	return recordRollingUndoHandle(ctx, s), nil
}

func (w *sqlBlockWorkspace) prepareCommit(ctx context.Context) error {
	// Ordinary DML may change the table descriptor and its internal row ID
	// counter. Check the complete staged write set before allowing publication.
	allowed := make(map[string]bool, 2*len(w.targets))
	var undoTarget *tableMeta
	changed := make([]string, 0, w.changed)
	for key, target := range w.targets {
		allowed[key] = true
		if target.changed {
			allowed[strings.TrimPrefix(seqKey(target.meta.Schema, target.meta.Name), metaPrefix)] = true
			undoTarget = target.meta
			changed = append(changed, key)
		}
	}
	scope := w.scope
	scope.metadataMu.Lock()
	for key := range scope.metadata.changed {
		if !allowed[key] {
			scope.metadataMu.Unlock()
			return sqlBlockWriteUnsupported()
		}
	}
	scope.metadataMu.Unlock()
	for key, target := range w.targets {
		if !target.changed {
			if err := scope.store.restoreSnapshotTableDescriptor(ctx, key); err != nil {
				return err
			}
			delete(w.targets, key)
		}
	}
	if w.forked {
		// Rebase merges values owned by the publishing workspace. Copy
		// inherited changed entries while preserving their base dependencies.
		scope.metadataMu.Lock()
		keys := make([]string, 0, len(scope.metadata.changed))
		for key := range scope.metadata.changed {
			keys = append(keys, key)
		}
		scope.metadataMu.Unlock()
		for _, key := range keys {
			if _, err := resolveSnapshotMetadata(ctx, key, true); err != nil {
				return err
			}
		}
	}
	if len(changed) == 1 {
		markRollingUndo(ctx, undoTarget)
	} else {
		slices.Sort(changed)
		scope.groupUndoTargets = changed
	}
	return nil
}
