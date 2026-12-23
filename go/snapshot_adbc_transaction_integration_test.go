// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func setTransactionAutocommit(t *testing.T, h *sqlHarness, value string) {
	t.Helper()
	opts := h.conn.(adbc.GetSetOptionsWithContext)
	if err := opts.SetOption(h.ctx, adbc.OptionKeyAutoCommit, value); err != nil {
		t.Fatal(err)
	}
	if option, err := opts.GetOption(h.ctx, adbc.OptionKeyAutoCommit); err != nil || option != value {
		t.Fatalf("autocommit is %q, want %q: %v", option, value, err)
	}
}

func TestSnapshotADBCTransactionCommitAndRollback(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
	h.exec(transferDebit)
	h.exec(insertLedger)
	h.expectRows(accountWithLedger, "400|-100")
	peer.expectRows(accountWithLedger, "500|0")
	// Setting the current mode again must leave pending writes staged.
	setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
	peer.expectRows(accountWithLedger, "500|0")
	if err := h.conn.Commit(h.ctx); err != nil {
		t.Fatal(err)
	}
	peer.expectRows(accountWithLedger, "400|-100")
	handles, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(handles) != 1 || !isGroupUndoHandle(handles[0]) {
		t.Fatalf("expected a multi-table undo handle, got %q", handles)
	}

	// A successful commit leaves manual mode enabled for a new transaction.
	h.exec(transferDebit)
	h.exec(insertLedger)
	h.expectRows(accountWithLedger, "300|-300")
	if err := h.conn.Rollback(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.expectRows(accountWithLedger, "400|-100")
	peer.expectRows(accountWithLedger, "400|-100")
	peer.exec("CALL redis_adbc.undo('" + handles[0] + "')")
	peer.expectRows(accountWithLedger, "500|0")
}

func TestSnapshotADBCTransactionConflict(t *testing.T) {
	for _, tc := range []struct {
		name, peerWrite, expected string
		enableAutocommit          bool
	}{
		{"accounts", "UPDATE accounts SET balance=510 WHERE id=1", "510|0", false},
		{"ledger", "INSERT INTO ledger VALUES (1,25)", "500|25", false},
		{"enable autocommit", "INSERT INTO ledger VALUES (1,25)", "500|25", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, peer := sqlBlockAccountsAndLedger(t)
			setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
			h.exec(transferDebit)
			h.exec(insertLedger)
			peer.exec(tc.peerWrite)
			opts := h.conn.(adbc.GetSetOptionsWithContext)
			var err error
			if tc.enableAutocommit {
				err = opts.SetOption(h.ctx, adbc.OptionKeyAutoCommit, adbc.OptionValueEnabled)
			} else {
				err = h.conn.Commit(h.ctx)
			}
			if sqlState(err) != "40001" {
				t.Fatalf("stale transaction: SQLSTATE %s, %v", sqlState(err), err)
			}
			if option, err := opts.GetOption(h.ctx, adbc.OptionKeyAutoCommit); err != nil || option != adbc.OptionValueDisabled {
				t.Fatalf("autocommit after conflict is %q: %v", option, err)
			}
			peer.expectRows(accountWithLedger, tc.expected)
			h.expectRows(accountWithLedger, tc.expected)
			if err := h.conn.Rollback(h.ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSnapshotADBCTransactionEnableAutocommit(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
	h.exec(transferDebit)
	h.exec(insertLedger)
	setTransactionAutocommit(t, h, adbc.OptionValueEnabled)
	peer.expectRows(accountWithLedger, "400|-100")

	// Ordinary managed writes once again publish per statement.
	h.exec(transferCredit)
	peer.expectRows("SELECT balance FROM accounts WHERE id=2", "400")
	if err := h.conn.Commit(h.ctx); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("commit in autocommit mode: %v", err)
	}
	if err := h.conn.Rollback(h.ctx); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("rollback in autocommit mode: %v", err)
	}
}

func TestSnapshotADBCTransactionCloseAndCancelledCommit(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
	h.exec(transferDebit)
	h.exec(insertLedger)

	cancelledCtx, cancel := context.WithCancel(h.ctx)
	cancel()
	if err := h.conn.Commit(cancelledCtx); !isStatus(err, adbc.StatusCancelled) {
		t.Fatalf("cancelled commit: %v", err)
	}
	h.expectRows(accountWithLedger, "400|-100")
	if err := h.conn.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	peer.expectRows(accountWithLedger, "500|0")
}

func TestSnapshotADBCTransactionRefusesLiveAndUnmanaged(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts map[string]string
	}{
		{"live", map[string]string{
			OptionStringSchemaOwnership: "live", OptionStringDefaultSchema: liveSchema, OptionStringLiveTables: "true",
		}},
		{"unmanaged", map[string]string{
			OptionStringForeignIndexesMode: "unmanaged", OptionStringDefaultSchema: unmanagedSchema,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := newSnapshotHarnessOptions(t, false, false, tc.opts)
			opts := h.conn.(adbc.GetSetOptionsWithContext)
			if err := opts.SetOption(h.ctx, adbc.OptionKeyAutoCommit, adbc.OptionValueDisabled); !isStatus(err, adbc.StatusNotImplemented) {
				t.Fatalf("autocommit=false on a %s connection: %v", tc.name, err)
			}
			setTransactionAutocommit(t, h, adbc.OptionValueEnabled)
			if err := h.conn.Commit(h.ctx); !isStatus(err, adbc.StatusInvalidState) {
				t.Fatalf("commit on a %s connection: %v", tc.name, err)
			}
			if err := h.conn.Rollback(h.ctx); !isStatus(err, adbc.StatusInvalidState) {
				t.Fatalf("rollback on a %s connection: %v", tc.name, err)
			}
		})
	}
}

func TestSnapshotADBCTransactionRejectsExternalWritesInManagedConnection(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{
		OptionStringLiveTables:              "true",
		OptionStringForeignIndexes:          "true",
		OptionStringForeignIndexesMode:      "unmanaged",
		OptionStringForeignIndexesDiscovery: "reference",
	})
	h.exec("CREATE TABLE redis_live.live_accounts (balance INTEGER)")
	h.exec("INSERT INTO redis_live.live_accounts VALUES (500)")
	if err := raw.Do(h.ctx, "FT.CREATE", "app_accounts", "ON", "HASH", "PREFIX", 1, "app:accounts:", "SCHEMA", "balance", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, "app:accounts:1", "balance", 500).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT balance FROM redis_foreign.app_accounts", "500")
	setTransactionAutocommit(t, h, adbc.OptionValueDisabled)
	for _, table := range []string{"redis_live.live_accounts", "redis_foreign.app_accounts"} {
		if err := h.execErr("UPDATE " + table + " SET balance=0"); !isStatus(err, adbc.StatusNotImplemented) {
			t.Fatalf("transactional write to %s: %v", table, err)
		}
		if err := h.conn.Rollback(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
	setTransactionAutocommit(t, h, adbc.OptionValueEnabled)
	h.expectRows("SELECT balance FROM redis_live.live_accounts", "500")
	h.expectRows("SELECT balance FROM redis_foreign.app_accounts", "500")
}
