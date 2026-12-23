// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

// SetAutocommit is invoked by driverbase for adbc.connection.autocommit.
// Turning autocommit back on commits the pending manual transaction.
func (c *connectionImpl) SetAutocommit(ctx context.Context, enabled bool) error {
	if c.store == nil || c.store.isClosed() {
		return errConnClosed
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	s := c.sess
	s.blockMu.Lock()
	if s.blockBusy || s.blockClosed {
		s.blockMu.Unlock()
		return errorf(adbc.StatusInvalidState, "the managed transaction is busy or closed")
	}
	if enabled == !s.adbcManual.Load() {
		s.blockMu.Unlock()
		return nil
	}
	if enabled {
		return c.finishADBCTransaction(ctx, TxnCommit, true)
	}
	if s.inBlock.Load() {
		s.blockMu.Unlock()
		return errorf(adbc.StatusInvalidState, "end the SQL BEGIN block before disabling ADBC autocommit")
	}

	store := c.store
	schema := s.currentSchema()
	if !store.snapshots || c.readerOnly || store.restrictedReader || store.schemaOwnershipLive ||
		schema == liveSchema || schema == foreignSchema || schema == unmanagedSchema {
		s.blockMu.Unlock()
		return errorf(adbc.StatusNotImplemented, "disabling autocommit requires a managed table connection")
	}
	store.sharedMu.Lock()
	defer store.sharedMu.Unlock()
	defer s.blockMu.Unlock()
	if store.sharedView != nil || store.sharedAcquiring {
		return errorf(adbc.StatusInvalidState, "release the shared read snapshot before disabling ADBC autocommit")
	}
	s.adbcManual.Store(true)
	s.inBlock.Store(true)
	return nil
}

func (c *connectionImpl) Commit(ctx context.Context) error {
	return c.endADBCTransaction(ctx, TxnCommit)
}

func (c *connectionImpl) Rollback(ctx context.Context) error {
	return c.endADBCTransaction(ctx, TxnRollback)
}

func (c *connectionImpl) endADBCTransaction(ctx context.Context, kind TxnKind) error {
	if c.store == nil || c.store.isClosed() {
		return errConnClosed
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	s := c.sess
	s.blockMu.Lock()
	if !s.adbcManual.Load() || s.blockBusy || s.blockClosed {
		s.blockMu.Unlock()
		return errorf(adbc.StatusInvalidState, "ending a managed transaction requires a connection with autocommit disabled and no active statement")
	}
	return c.finishADBCTransaction(ctx, kind, false)
}

// The caller holds blockMu. Register a pending publication with the connection
// so Close can cancel it and wait for workspace cleanup.
func (c *connectionImpl) finishADBCTransaction(ctx context.Context, kind TxnKind, enableAutocommit bool) error {
	if kind == TxnCommit && c.sess.blockWorkspace != nil {
		var transport *executionTransport
		ctx, transport = c.executionContext(ctx, &c.streams)
		if transport != nil {
			defer transport.finish()
		}
	}
	_, err := c.sess.finishBlock(ctx, kind, false, enableAutocommit)
	return executionCloseError(ctx, err)
}
