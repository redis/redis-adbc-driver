// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestSnapshotSQLTransactionReadCommitted(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN ISOLATION LEVEL READ COMMITTED")
	h.expectRows("SHOW transaction_isolation", "read committed")
	h.expectRows(accountWithLedger, "500|0")
	peer.exec("UPDATE accounts SET balance=510 WHERE id=1")
	h.expectRows(accountWithLedger, "510|0")
	h.exec(transferDebit)
	h.expectRows(accountWithLedger, "410|0")
	peer.exec("INSERT INTO ledger VALUES (1,25)")
	h.expectRows(accountWithLedger, "410|25")
	h.exec("INSERT INTO ledger VALUES (1,-100)")
	peer.expectRows(accountWithLedger, "510|25")
	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "410|-75")
}

func TestSnapshotSQLTransactionReadCommittedRejectsStaleWrite(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN ISOLATION LEVEL READ COMMITTED; " + transferDebit)
	peer.exec("UPDATE accounts SET balance=510 WHERE id=1")
	if err := h.execErr(insertLedger); sqlState(err) != "40001" {
		t.Fatalf("expected stale transaction, got %v", err)
	}
	h.exec("ROLLBACK")
	peer.expectRows(accountWithLedger, "510|0")
}

func TestSnapshotSQLTransactionRepeatableRead(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
	h.expectRows("SHOW transaction_isolation", "repeatable read")
	h.expectRows(accountWithLedger, "500|0")
	peer.exec("INSERT INTO ledger VALUES (1,25)")
	h.expectRows(accountWithLedger, "500|0")
	h.exec(transferDebit)
	h.expectRows(accountWithLedger, "400|0")
	if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
		t.Fatalf("expected conflict with a read dependency, got %v", err)
	}
	peer.expectRows(accountWithLedger, "500|25")
}

func TestSnapshotSQLTransactionSerializable(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("CREATE TABLE unrelated(v INTEGER)")
	h.exec("BEGIN ISOLATION LEVEL SERIALIZABLE")
	h.expectRows("SHOW TRANSACTION ISOLATION LEVEL", "serializable")
	h.exec(transferDebit)
	peer.exec("INSERT INTO unrelated VALUES (7)")
	if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
		t.Fatalf("expected serializable conflict, got %v", err)
	}
	peer.expectRows(accountWithLedger, "500|0")
	h.exec("BEGIN ISOLATION LEVEL SERIALIZABLE; " + transferDebit + "; COMMIT")
	peer.expectRows(accountWithLedger, "400|0")
}

func TestSnapshotSQLTransactionReadOnly(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("CREATE SEQUENCE tx_sequence")
	for _, sql := range []string{
		transferDebit, insertLedger, "CREATE TABLE disallowed(v INTEGER)",
		"WITH write_rows AS (DELETE FROM ledger RETURNING amount) SELECT * FROM write_rows",
		"SELECT nextval('tx_sequence')", "SELECT setval('tx_sequence',20)",
	} {
		h.exec("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY")
		h.expectRows("SHOW transaction_read_only", "on")
		if err := h.execErr(sql); sqlState(err) != "25006" {
			t.Fatalf("%s: expected read-only error, got %v", sql, err)
		}
		h.exec("ROLLBACK")
	}
	peer.expectRows(accountWithLedger, "500|0")
	h.expectRows("SELECT nextval('tx_sequence')", "1")

	h.exec("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY")
	h.expectRows(accountWithLedger, "500|0")
	peer.exec(transferDebit)
	h.expectRows(accountWithLedger, "500|0")
	h.exec("COMMIT")
	h.expectRows(accountWithLedger, "400|0")
}

func TestSnapshotADBCTransactionModeDefaultsAndBoundaries(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY")
	h.expectRows("SHOW default_transaction_isolation", "repeatable read")
	h.expectRows("SHOW default_transaction_read_only", "on")
	setTransactionAutocommit(t, h, "false")
	h.expectRows("SHOW transaction_read_only", "on")
	h.expectRows(accountWithLedger, "500|0")
	if err := h.execErr("SET TRANSACTION READ WRITE"); sqlState(err) != "25001" {
		t.Fatalf("changed access mode after SELECT: %v", err)
	}
	if err := h.conn.Rollback(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.exec("SET TRANSACTION READ WRITE")
	h.exec(transferDebit)
	if err := h.conn.Commit(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SHOW transaction_read_only", "on")
	peer.expectRows(accountWithLedger, "400|0")
}

func TestSnapshotSQLTransactionModesRequireManagedConnection(t *testing.T) {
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
			if err := h.execErr("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY"); sqlState(err) != stateFeatureNotSupported {
				t.Fatalf("expected managed-only mode, got %v", err)
			}
			h.expectRows("SHOW transaction_read_only", "off")
		})
	}
}

func TestSnapshotSQLTransactionReadCommittedRollbackToSavepoint(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN ISOLATION LEVEL READ COMMITTED; " + transferDebit + "; SAVEPOINT checkpoint")
	peer.exec("INSERT INTO ledger VALUES (1,25)")
	h.expectRows(accountWithLedger, "400|25")
	h.exec("INSERT INTO ledger VALUES (1,-100)")
	h.expectRows(accountWithLedger, "400|-75")
	h.exec("ROLLBACK TO checkpoint")
	h.expectRows(accountWithLedger, "400|25")
	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "400|25")
}

func TestSnapshotSQLTransactionIsolationRejectsExternalSources(t *testing.T) {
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
	for _, table := range []string{"redis_live.live_accounts", "redis_foreign.app_accounts"} {
		h.expectRows("SELECT balance FROM "+table, "500")
		h.exec("BEGIN ISOLATION LEVEL REPEATABLE READ")
		if err := h.execErr("SELECT balance FROM " + table); sqlState(err) != stateFeatureNotSupported {
			t.Fatalf("isolated read from %s: %v", table, err)
		}
		h.exec("ROLLBACK")
	}
}
