// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"

	"github.com/apache/arrow-adbc/go/adbc"
)

type sqlBlockSavepoint struct {
	name      string
	workspace *sqlBlockWorkspace
}

// The caller holds blockMu.
func (s *session) hasSQLSavepoint(w *sqlBlockWorkspace) bool {
	for _, checkpoint := range s.blockSavepoints {
		if checkpoint.workspace == w {
			return true
		}
	}
	return false
}

func discardSQLSavepoints(checkpoints []sqlBlockSavepoint, keep, active *sqlBlockWorkspace, retained ...sqlBlockSavepoint) {
	protected := map[*sqlBlockWorkspace]bool{keep: true}
	for _, checkpoint := range retained {
		protected[checkpoint.workspace] = true
	}
	if !protected[active] {
		active.discard()
		protected[active] = true
	}
	for _, checkpoint := range checkpoints {
		w := checkpoint.workspace
		if !protected[w] {
			protected[w] = true
			w.discard()
		}
	}
}

func (e *executor) runSQLSavepoint(ctx context.Context, st *TransactionStmt) error {
	s := e.sess
	s.blockMu.Lock()
	if !s.inBlock.Load() {
		s.blockMu.Unlock()
		return stateErrorf("25P01", "%s can only be used in transaction blocks", st.Word)
	}
	if s.blockBusy || s.blockClosed {
		s.blockMu.Unlock()
		return errorf(adbc.StatusInvalidState, "the SQL block is busy or closed")
	}
	if s.blockFailed && st.Kind != TxnRollbackTo {
		s.blockMu.Unlock()
		return stateErrorf("25P02", "the SQL block failed; run ROLLBACK or ROLLBACK TO SAVEPOINT")
	}
	if st.Kind == TxnRollbackTo || st.Kind == TxnRelease {
		for i := len(s.blockSavepoints) - 1; i >= 0; i-- {
			if s.blockSavepoints[i].name != st.Savepoint {
				continue
			}
			if st.Kind == TxnRelease {
				// Keep the active workspace and any checkpoint still named
				// by an older entry. Several names can share a workspace.
				released, keep := s.blockSavepoints[i:], s.blockWorkspace
				s.blockSavepoints = s.blockSavepoints[:i:i]
				retained := s.blockSavepoints
				s.blockMu.Unlock()
				discardSQLSavepoints(released, keep, nil, retained...)
				return nil
			}
			keep := s.blockSavepoints[i].workspace
			old, newer := s.blockWorkspace, s.blockSavepoints[i+1:]
			// The named checkpoint remains available for another rollback.
			s.blockSavepoints = s.blockSavepoints[: i+1 : i+1]
			s.blockWorkspace = keep
			s.blockFailed = false
			s.blockMu.Unlock()
			discardSQLSavepoints(newer, keep, old)
			return nil
		}
		s.blockMu.Unlock()
		return stateErrorf("3B001", "savepoint %q does not exist", st.Savepoint)
	}
	if e.store == nil || !e.store.snapshots || e.store.restrictedReader {
		s.blockMu.Unlock()
		return stateErrorf(stateFeatureNotSupported, "SAVEPOINT requires a managed snapshot connection")
	}
	w := s.blockWorkspace
	s.blockWorkspace = nil
	s.blockBusy = true
	s.blockMu.Unlock()

	ctx, cancel := statementOperationContext(ctx, s)
	defer cancel()
	var err error
	if w == nil {
		w, err = e.beginSQLBlockWorkspace(ctx)
	}
	if err == nil {
		err = w.freeze(ctx)
	}

	s.blockMu.Lock()
	if err == nil && !s.blockClosed {
		s.blockSavepoints = append(s.blockSavepoints, sqlBlockSavepoint{name: st.Savepoint, workspace: w})
		s.blockWorkspace = w
	}
	s.blockBusy = false
	s.blockFailed = err != nil
	keep := s.hasSQLSavepoint(w)
	s.blockMu.Unlock()
	if !keep {
		w.discard()
	}
	return err
}

func (w *sqlBlockWorkspace) freeze(ctx context.Context) error {
	scope := w.scope
	ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
	if w.frozen {
		return scope.pin.valid(ctx)
	}
	if err := w.prepareCommit(ctx); err != nil {
		return err
	}
	if err := scope.store.prepareSnapshotPublication(ctx, scope.pin); err != nil {
		return err
	}
	n, err := scope.store.snapshotControl(ctx, "seal", scope.pin.token, scope.id, scope.pin.root).Int()
	if err != nil {
		return wrapRedis(err, "failed to seal managed savepoint")
	}
	if n != 1 {
		return errorf(adbc.StatusIO, "managed savepoint lease expired before sealing")
	}
	w.frozen = true
	return nil
}

func (w *sqlBlockWorkspace) fork(ctx context.Context) (*sqlBlockWorkspace, error) {
	parent := w.scope
	s := parent.store
	pin := &snapshotPin{ctx: context.Background(), store: s, token: snapshotID(), root: parent.pin.root,
		stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.snapshotControl(ctx, "acquire_fork", pin.token, "", pin.root, parent.pin.token).Err(); err != nil {
		return nil, wrapRedis(err, "failed to pin managed savepoint base")
	}
	go pin.heartbeat()
	ctx = context.WithValue(ctx, snapshotContextKey{}, parent)
	work, _, err := s.beginSnapshotWriteFrom(ctx, pin, parent)
	if err != nil {
		pin.release()
		return nil, err
	}
	return &sqlBlockWorkspace{scope: snapshotOf(work), targets: maps.Clone(w.targets), changed: w.changed, forked: true}, nil
}
