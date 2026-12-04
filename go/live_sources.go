// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

// liveManagedSourceRows bounds the managed and temporary rows one live write
// reads into memory. It matches the managed staging budget's row-write limit.
// It is a variable only so tests can lower it.
var liveManagedSourceRows = 100_000

// liveManagedSourceError is the isolated live store's refusal of a table that
// is not live. A live write resolves such a FROM item through its parent
// executor (see liveManagedSources); every other isolated-store lookup, such
// as Arrow appends, keeps the refusal.
type liveManagedSourceError struct{ error }

func (e liveManagedSourceError) Unwrap() error { return e.error }

func errLiveManagedSource() error {
	return liveManagedSourceError{errorf(adbc.StatusNotImplemented, "live writes may read only live tables")}
}

// liveManagedSources lets a live write read managed and temporary tables (and
// views over them). The isolated live executor still resolves only live tables,
// so nothing it runs can address managed rows. Each managed FROM item is read
// once, with SELECT * on the parent executor, under one read snapshot that
// every managed source of the statement shares; the live write then reads
// those rows from memory. As in ordinary SELECTs that join live and managed
// tables, only the managed portion is frozen. The rows are bounded
// (liveManagedSourceRows), and predicates are not pushed into the managed scan.
type liveManagedSources struct {
	parent *executor
	sctx   context.Context // the shared read snapshot, once acquired
	pin    *snapshotPin
	tables map[TableName]*tableMeta
	rows   int
}

func newLiveManagedSources(parent *executor) *liveManagedSources {
	return &liveManagedSources{parent: parent, tables: map[TableName]*tableMeta{}}
}

func (m *liveManagedSources) release() {
	if m != nil && m.pin != nil {
		m.pin.release()
		m.pin = nil
	}
}

func (m *liveManagedSources) load(ctx context.Context, t TableName) (*tableMeta, error) {
	if meta := m.tables[t]; meta != nil {
		return meta, nil
	}
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	if m.sctx == nil {
		base := context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
		sctx, pin, err := m.parent.store.acquireSnapshot(base)
		if err != nil {
			return nil, err
		}
		m.sctx, m.pin = sctx, pin
		if err := m.parent.store.refreshSnapshotTemp(sctx); err != nil {
			return nil, err
		}
	}
	// A fresh copy of the parent executor reads the source as an ordinary
	// SELECT; it shares no plan state with the live executor.
	src := *m.parent
	src.liveSources = nil
	table := t
	sel := &SelectStmt{Items: []SelectItem{{Star: true}}, From: &table}
	res, err := src.execute(m.sctx, ParsedStmt{Stmt: sel}, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	if res.stream != nil {
		return nil, errorf(adbc.StatusInternal, "live write managed source returned a stream")
	}
	if m.rows+len(res.rows) > liveManagedSourceRows {
		return nil, stateErrorf("54000", "a live write reads managed and temporary sources into memory, at most %d rows per statement; %s exceeds that", liveManagedSourceRows, t)
	}
	m.rows += len(res.rows)
	meta, err := memTable(t.Name, res.cols, res.rows, nil)
	if err != nil {
		return nil, err
	}
	m.tables[t] = meta
	return meta, nil
}
