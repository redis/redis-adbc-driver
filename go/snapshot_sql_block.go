// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

type sqlBlockWorkspace struct {
	scope  *snapshotScope
	target *tableMeta
	dirty  bool
}

func sqlBlockWriteUnsupported() error {
	return stateErrorf(stateFeatureNotSupported, "BEGIN blocks support ordinary SQL writes to one permanent managed table")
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
	s.blockMu.Unlock()
	w.discard()
}

func (s *session) closeSQLBlock() {
	if s == nil {
		return
	}
	s.blockMu.Lock()
	w := s.blockWorkspace
	s.blockWorkspace = nil
	s.blockClosed = true
	s.blockMu.Unlock()
	// An active statement owns its workspace until it exits.
	w.discard()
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
	target := dmlTarget(ps.Stmt)
	_, read := ps.Stmt.(*SelectStmt)
	switch ps.Stmt.(type) {
	case *SetStmt, *ShowStmt, *DropPartitionResultStmt:
		s.blockMu.Unlock()
		return res, false, nil
	}
	changingCTE := false
	for _, cte := range statementWith(ps.Stmt) {
		changingCTE = changingCTE || cte.Statement != nil
	}
	if read && w == nil && !changingCTE {
		s.blockMu.Unlock()
		return res, false, nil
	}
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
		s.blockMu.Unlock()
		w.discard()
	}()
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
	ctx, cancel := statementOperationContext(ctx, s)
	defer cancel()
	if w == nil {
		w, err = e.beginSQLBlockWorkspace(ctx, target)
		if err != nil {
			return res, true, err
		}
	}
	wctx := context.WithValue(ctx, snapshotContextKey{}, w.scope)
	if err := w.scope.pin.validLocal(wctx); err != nil {
		return res, true, err
	}
	if target != nil {
		if _, err := e.targetCatalog(wctx, target.Catalog); err != nil {
			return res, true, err
		}
		schema, table, err := e.resolveTable(*target)
		if err != nil {
			return res, true, err
		}
		if schema != w.target.Schema || table != w.target.Name {
			return res, true, sqlBlockWriteUnsupported()
		}
	}
	res, err = e.executeResolved(wctx, ps, params, types, nil)
	if err == nil {
		err = w.scope.pin.valid(wctx)
	}
	if err == nil && target != nil && res.affected != 0 {
		w.dirty = true
	}
	return res, true, err
}

func (e *executor) beginSQLBlockWorkspace(ctx context.Context, target *TableName) (*sqlBlockWorkspace, error) {
	// Keep a renewable base reference without taking exclusive writer
	// admission. Peers can publish and the commit CAS checks the dependency.
	base, pin, err := e.store.acquireSnapshotWithLifetime(ctx, context.Background(), true)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			pin.release()
		}
	}()
	meta, err := e.snapshotWriteTarget(base, target)
	if _, live := err.(liveWriteRoute); live {
		return nil, sqlBlockWriteUnsupported()
	}
	if err != nil {
		return nil, err
	}
	if !snapshotUndoEligible(meta) {
		return nil, sqlBlockWriteUnsupported()
	}
	work, id, err := e.store.beginSnapshotWrite(base, pin)
	if err != nil {
		return nil, err
	}
	if err := e.store.prepareSnapshotTable(work, meta.Schema, meta.Name); err != nil {
		e.store.abortSnapshot(pin, id)
		return nil, err
	}
	keep = true
	return &sqlBlockWorkspace{scope: snapshotOf(work), target: meta}, nil
}

func (w *sqlBlockWorkspace) commit(ctx context.Context, s *session) error {
	if w == nil || !w.dirty {
		w.discard()
		return nil
	}
	ctx, cancel := statementOperationContext(ctx, s)
	defer cancel()
	scope := w.scope
	defer scope.pin.release()
	ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
	markRollingUndo(ctx, w.target)
	if scope.undoTarget == "" {
		scope.store.abortSnapshot(scope.pin, scope.id)
		return sqlBlockWriteUnsupported()
	}
	if err := scope.store.publishSnapshot(ctx, scope.pin, scope.id); err != nil {
		scope.store.abortSnapshot(scope.pin, scope.id)
		if sqlState(err) == "40001" {
			return stateErrorf("40001", "a managed snapshot dependency changed during the SQL block; retry from BEGIN")
		}
		return err
	}
	recordRollingUndoHandle(ctx, s)
	return nil
}
