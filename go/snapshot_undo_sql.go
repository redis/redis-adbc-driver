// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

const sqlUndoHandleSetting = "redis_adbc.undo_handle"

func undoReturningUnsupported() error {
	return stateErrorf(stateFeatureNotSupported, "redis_adbc.undo_handle() requires a standalone RETURNING item on an ordinary single-table managed write")
}

func undoReturningList(st Stmt) []SelectItem {
	if list := returningList(st); list != nil {
		for _, item := range *list {
			if item.UndoHandle {
				return *list
			}
		}
	}
	return nil
}

var lastUndoHandleSetting = setting{
	name: sqlUndoHandleSetting,
	desc: "Undo handle for the last eligible managed write on this connection.",
	initial: func(s *session) paramValue {
		if handle := s.lastUndoHandle.Load(); handle != nil {
			return paramValue{text: *handle}
		}
		return paramValue{}
	},
}

// ManagedUndoStmt invokes the driver procedure redis_adbc.undo(handle text).
type ManagedUndoStmt struct {
	Handle Expr
}

func (*ManagedUndoStmt) stmtNode() {}

func (st *ManagedUndoStmt) argumentQuery() *SelectStmt {
	return &SelectStmt{Items: []SelectItem{{Expr: st.Handle}}}
}

func (p *parser) parseManagedUndoCall() (Stmt, error) {
	p.next() // CALL
	name, err := p.parseDottedName()
	if err != nil {
		return nil, err
	}
	if len(name) != 2 || name[0] != "redis_adbc" || name[1] != "undo" {
		return nil, stateErr(stateUndefinedFunction, "unknown procedure (expected redis_adbc.undo)")
	}
	if err := p.expectOp("("); err != nil {
		return nil, err
	}
	if next := p.peekAt(1); next.kind == tokOp && (next.text == "=>" || next.text == ":=") {
		arg, err := p.parseIdent()
		if err != nil {
			return nil, err
		}
		if arg != "handle" {
			return nil, stateErr(stateUndefinedFunction, "redis_adbc.undo has no argument named %q", arg)
		}
		p.next()
	}
	handle, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	if isAggregate(handle) || containsWindow(handle) || exprContains(handle, func(expr Expr) bool {
		_, ok := expr.(*Subquery)
		return ok
	}) {
		return nil, stateErr(stateFeatureNotSupported, "redis_adbc.undo requires a scalar argument without subqueries, aggregates, or window functions")
	}
	return &ManagedUndoStmt{Handle: handle}, nil
}

func (e *executor) runManagedUndoCall(ctx context.Context, call *ManagedUndoStmt, params []Value, paramTypes []ColType) error {
	if e.store == nil || !e.store.snapshots || snapshotOf(ctx) != nil || e.retained != nil || snapshotOperationRequestOf(ctx) != nil {
		return errorf(adbc.StatusNotImplemented, "redis_adbc.undo requires an ordinary managed write connection")
	}
	if e.store.restrictedReader {
		return errorf(adbc.StatusUnauthorized, "restricted snapshot readers cannot undo writes")
	}
	ctx, cancel := statementOperationContext(ctx, e.sess)
	defer cancel()
	// Evaluate exactly once through SQL's normal expression and parameter
	// handling. Its read snapshot is released before taking writer admission.
	result, err := e.execute(ctx, ParsedStmt{Stmt: call.argumentQuery()}, params, paramTypes, nil)
	if err != nil {
		return err
	}
	if len(result.rows) != 1 || len(result.rows[0]) != 1 {
		return stateErrorf(stateInvalidParameter, "redis_adbc.undo requires one handle")
	}
	handle := result.rows[0][0]
	if handle.Null || handle.T.Kind != KindString || (!snapshotMetadataID(handle.S) && !validRollingUndoHandle(handle.S)) {
		return stateErrorf(stateInvalidParameter, "redis_adbc.undo requires a valid text undo handle")
	}
	return e.store.undoManagedWrite(ctx, handle.S)
}

func (s *store) undoManagedWrite(ctx context.Context, handle string) error {
	if validRollingUndoHandle(handle) {
		return s.undoRollingSnapshotWrite(ctx, handle)
	}
	return s.undoSnapshotWrite(ctx, handle)
}

func groupUndoColumns() []resultColumn {
	return []resultColumn{{Name: "undo_handle", Type: ColType{Kind: KindString}}}
}

func (s *session) commitReturnsGroupUndo() bool {
	if s == nil {
		return false
	}
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	return s.blockWorkspace != nil && s.blockWorkspace.changed > 1
}
