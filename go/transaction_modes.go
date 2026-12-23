// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

type transactionIsolation string

const (
	isolationReadCommitted  transactionIsolation = "read committed"
	isolationRepeatableRead transactionIsolation = "repeatable read"
	isolationSerializable   transactionIsolation = "serializable"
)

type transactionAccess uint8

const (
	transactionAccessDefault transactionAccess = iota
	transactionReadWrite
	transactionReadOnly
)

type transactionModes struct {
	// Empty isolation preserves the first-write snapshot used by existing blocks.
	isolation  transactionIsolation
	access     transactionAccess
	deferrable int8 // 1 is DEFERRABLE, -1 is NOT DEFERRABLE
}

func (m transactionModes) apply(update transactionModes) transactionModes {
	if update.isolation != "" {
		m.isolation = update.isolation
	}
	if update.access != transactionAccessDefault {
		m.access = update.access
	}
	if update.deferrable != 0 {
		m.deferrable = update.deferrable
	}
	return m
}

func (m transactionModes) isolationName() string {
	if m.isolation == "" {
		return string(isolationReadCommitted)
	}
	return string(m.isolation)
}

func (m transactionModes) readOnly() bool { return m.access == transactionReadOnly }

func (m transactionModes) pinnedReads() bool {
	return m.isolation == isolationRepeatableRead || m.isolation == isolationSerializable
}

func (m transactionModes) requiresManagedSources() bool {
	return m.isolation != "" || m.readOnly()
}

func transactionReadOnlySetting(m transactionModes) paramValue {
	if m.readOnly() {
		return paramValue{text: "on"}
	}
	return paramValue{text: "off"}
}

func (s *session) visibleTransactionModes(defaults bool) transactionModes {
	if s == nil {
		return transactionModes{}
	}
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	if defaults || !s.inBlock.Load() {
		return s.defaultModes
	}
	return s.blockModes
}

func (s *session) hasManagedTransactionModes() bool {
	return s != nil && s.inBlock.Load() && s.visibleTransactionModes(false).requiresManagedSources()
}

func supportsManagedTransactionModes(store *store, schema string) bool {
	return store != nil && store.snapshots && !store.restrictedReader && !store.schemaOwnershipLive &&
		schema != liveSchema && schema != foreignSchema && schema != unmanagedSchema
}

// configureSQLTransaction runs under blockMu.
func (e *executor) configureSQLTransaction(st *TransactionStmt) error {
	s := e.sess
	if s.blockFailed && st.Kind != TxnBegin {
		return stateErrorf("25P02", "the SQL block failed; run ROLLBACK")
	}
	switch st.Kind {
	case TxnBegin:
		if s.inBlock.Load() {
			return nil
		}
	case TxnSetModes:
		if !s.inBlock.Load() {
			// PostgreSQL treats SET TRANSACTION outside a block as a warning.
			return nil
		}
		if s.blockStarted || s.blockWorkspace != nil {
			return stateErrorf("25001", "SET TRANSACTION must precede the first query, write, or savepoint")
		}
	}
	base := s.defaultModes
	if st.Kind == TxnSetModes {
		base = s.blockModes
	}
	modes := base.apply(st.Modes)
	if modes.requiresManagedSources() && !supportsManagedTransactionModes(e.store, s.currentSchema()) {
		return stateErrorf(stateFeatureNotSupported, "transaction isolation and read-only mode require a managed connection")
	}
	if modes.deferrable == 1 && modes.isolation == isolationSerializable && modes.readOnly() {
		return stateErrorf(stateFeatureNotSupported, "SERIALIZABLE READ ONLY DEFERRABLE is unavailable")
	}
	if st.Kind == TxnSetDefaults {
		s.defaultModes = modes
	} else {
		s.blockModes = modes
		s.inBlock.Store(true)
	}
	return nil
}

type transactionModesContextKey struct{}

func sqlTransactionModes(ctx context.Context) transactionModes {
	modes, _ := ctx.Value(transactionModesContextKey{}).(transactionModes)
	return modes
}

func readOnlyTransactionError() error {
	return stateErrorf("25006", "cannot execute a write in a read-only transaction")
}
