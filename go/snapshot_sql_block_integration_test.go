// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

const (
	transferDebit   = "UPDATE accounts SET balance=balance-100 WHERE id=1"
	transferCredit  = "UPDATE accounts SET balance=balance+100 WHERE id=2"
	accountBalances = "SELECT balance FROM accounts ORDER BY id"
)

func sqlBlockAccounts(t *testing.T) (*sqlHarness, *sqlHarness) {
	t.Helper()
	h, _, db := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE accounts(id INTEGER, balance INTEGER CHECK(balance>=0))")
	h.exec("INSERT INTO accounts VALUES (1,500),(2,300)")
	conn, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(h.ctx) })
	return h, &sqlHarness{t: t, ctx: h.ctx, conn: conn}
}

func TestSnapshotSQLBlockCommitTransfer(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	h.exec("CREATE TABLE other(v INTEGER)")
	before, _ := h.query("SHOW redis_adbc.undo_handle")
	h.exec("BEGIN")
	h.exec(transferDebit)
	h.expectRows(accountBalances, "400", "300")
	peer.expectRows(accountBalances, "500", "300")
	peer.exec("INSERT INTO other VALUES (9)")
	h.exec(transferCredit)
	h.expectRows(accountBalances, "400", "400")
	h.expectRows("SHOW redis_adbc.undo_handle", before...)
	peer.expectRows(accountBalances, "500", "300")
	h.exec("COMMIT")
	peer.expectRows(accountBalances, "400", "400")
	peer.expectRows("SELECT v FROM other", "9")
	handle, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(handle) != 1 || !validRollingUndoHandle(handle[0]) || handle[0] == before[0] {
		t.Fatalf("expected one new undo handle for the committed block, got %q", handle)
	}
	peer.exec("CALL redis_adbc.undo('" + handle[0] + "')")
	peer.expectRows(accountBalances, "500", "300")
	peer.expectRows("SELECT v FROM other", "9")
}

func TestSnapshotSQLBlockRollbackTransfer(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	h.exec("BEGIN; " + transferDebit + "; " + transferCredit + "; ROLLBACK")
	peer.expectRows(accountBalances, "500", "300")
	h.exec("BEGIN; " + transferDebit)
	peer.exec("UPDATE accounts SET balance=balance+20 WHERE id=2")
	h.exec("ROLLBACK AND CHAIN")
	h.exec(transferDebit)
	h.exec("COMMIT")
	peer.expectRows(accountBalances, "400", "320")
}

func TestSnapshotSQLBlockCommitConflict(t *testing.T) {
	for _, timing := range []string{"between writes", "after both writes"} {
		t.Run(timing, func(t *testing.T) {
			h, peer := sqlBlockAccounts(t)
			h.exec("BEGIN; " + transferDebit)
			if timing == "after both writes" {
				h.exec(transferCredit)
			}
			peer.exec("UPDATE accounts SET balance=balance+20 WHERE id=2")
			if timing == "between writes" {
				h.exec(transferCredit)
			}
			h.expectRows(accountBalances, "400", "400")
			peer.expectRows(accountBalances, "500", "320")
			if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
				t.Fatalf("stale commit: SQLSTATE %s, %v", sqlState(err), err)
			}
			h.expectRows(accountBalances, "500", "320")
			peer.expectRows(accountBalances, "500", "320")
		})
	}
}

func TestSnapshotSQLBlockPublicationRace(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE accounts(id INTEGER,balance INTEGER)")
	h.exec("INSERT INTO accounts VALUES (1,500),(2,300)")
	h.exec("BEGIN; " + transferDebit + "; " + transferCredit)
	peer := snapshotTestStore(t, raw)
	peerCtx, peerPin, peerID := snapshotStageSQL(t, peer, h.ctx, "accounts",
		"UPDATE accounts SET balance=320 WHERE id=2")
	defer peerPin.release()
	hook := &snapshotUndoPublishHook{before: func() {
		if err := peer.publishSnapshot(peerCtx, peerPin, peerID); err != nil {
			t.Fatal(err)
		}
	}}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	addTestHook(st.(*statementImpl).conn.store.client, hook)
	if err := h.execErr("COMMIT"); !hook.fired.Load() || sqlState(err) != "40001" {
		t.Fatalf("publication race: SQLSTATE %s, %v", sqlState(err), err)
	}
	h.expectRows(accountBalances, "500", "320")
}

func TestSnapshotSQLBlockFailedWriteDiscardsWorkspace(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	if err := h.execErr("BEGIN; " + transferDebit + "; UPDATE accounts SET balance=-1 WHERE id=2; COMMIT"); sqlState(err) != stateCheck {
		t.Fatalf("second write should fail its constraint: %v", err)
	}
	if err := h.execErr("COMMIT"); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("commit after failed write: %v", err)
	}
	peer.expectRows(accountBalances, "500", "300")

	h.exec("BEGIN; " + transferDebit)
	if err := h.execErr("UPDATE accounts SET"); err == nil {
		t.Fatal("invalid update should fail parsing")
	}
	if err := h.execErr("COMMIT"); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("commit after parse failure: %v", err)
	}
	peer.expectRows(accountBalances, "500", "300")
}

func TestSnapshotSQLBlockRejectsUnsupportedWrites(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	h.exec("CREATE TEMP TABLE scratch(v INTEGER)")
	for _, sql := range []string{
		"INSERT INTO scratch VALUES (1)", "TRUNCATE accounts",
	} {
		h.exec("BEGIN; " + transferDebit)
		if err := h.execErr(sql); !isStatus(err, adbc.StatusNotImplemented) {
			t.Fatalf("unsupported write %q: %v", sql, err)
		}
		h.exec("ROLLBACK")
		peer.expectRows(accountBalances, "500", "300")
	}
	h.expectRows("SELECT COUNT(*) FROM scratch", "0")
}

func TestSnapshotSQLBlockInNamedCatalog(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE DATABASE analytics")
	h.exec("CREATE TABLE analytics.public.accounts(balance INTEGER)")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.(*statementImpl).conn.SetCurrentCatalog(h.ctx, "analytics"); err != nil {
		t.Fatal(err)
	}
	h.exec("BEGIN; INSERT INTO accounts VALUES (500); UPDATE accounts SET balance=400; COMMIT")
	h.expectRows("SELECT balance FROM accounts", "400")
}

func TestSnapshotSQLBlockCloseDiscardsWorkspace(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	h.exec("BEGIN; " + transferDebit)
	if err := h.conn.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	peer.expectRows(accountBalances, "500", "300")
}

const (
	insertLedger      = "INSERT INTO ledger SELECT id,balance-500 FROM accounts WHERE id=1"
	accountWithLedger = "SELECT balance,(SELECT COALESCE(SUM(amount),0) FROM ledger) FROM accounts WHERE id=1"
)

func sqlBlockAccountsAndLedger(t *testing.T) (*sqlHarness, *sqlHarness) {
	t.Helper()
	h, peer := sqlBlockAccounts(t)
	h.exec("CREATE TABLE ledger(account_id INTEGER, amount INTEGER CHECK(amount<>0))")
	return h, peer
}

func TestSnapshotSQLBlockCommitMultipleTables(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("CREATE TABLE unrelated(v INTEGER)")
	h.exec("BEGIN; " + transferDebit)
	peer.expectRows(accountWithLedger, "500|0")
	h.exec(insertLedger)
	h.expectRows(accountWithLedger, "400|-100")
	peer.expectRows(accountWithLedger, "500|0")
	peer.exec("INSERT INTO unrelated VALUES (7)")
	st, err := peer.conn.NewStatement(peer.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(peer.ctx)
	reader := st.(*statementImpl).conn.store
	old, pin, err := reader.acquireSnapshot(peer.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()

	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "400|-100")
	res := snapshotExecuteTest(t, reader, old, accountWithLedger)
	if len(res.rows) != 1 || res.rows[0][0].I != 500 || res.rows[0][1].I != 0 {
		t.Fatalf("reader pinned before commit saw %v", res.rows)
	}
	peer.expectRows("SELECT v FROM unrelated", "7")
}

func TestSnapshotSQLBlockMultipleTableConflict(t *testing.T) {
	for _, tc := range []struct {
		name, peerWrite, want string
		beforeLedger          bool
	}{
		{"accounts", "UPDATE accounts SET balance=510 WHERE id=1", "510|0", false},
		{"ledger", "INSERT INTO ledger VALUES (1,25)", "500|25", false},
		{"ledger before first write to it", "INSERT INTO ledger VALUES (1,25)", "500|25", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, peer := sqlBlockAccountsAndLedger(t)
			h.exec("BEGIN; " + transferDebit)
			if tc.beforeLedger {
				peer.exec(tc.peerWrite)
			}
			h.exec(insertLedger)
			if !tc.beforeLedger {
				peer.exec(tc.peerWrite)
			}
			h.expectRows(accountWithLedger, "400|-100")
			if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
				t.Fatalf("commit after peer write: SQLSTATE %s, %v", sqlState(err), err)
			}
			h.expectRows(accountWithLedger, tc.want)
			peer.expectRows(accountWithLedger, tc.want)
		})
	}
}

func TestSnapshotSQLBlockDiscardsMultipleTables(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	block := "BEGIN; " + transferDebit + "; " + insertLedger
	h.exec(block + "; ROLLBACK")
	peer.expectRows(accountWithLedger, "500|0")
	if err := h.execErr(block + "; INSERT INTO ledger VALUES (1,0); COMMIT"); sqlState(err) != stateCheck {
		t.Fatalf("invalid ledger write: %v", err)
	}
	if err := h.execErr("COMMIT"); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("commit after failed write: %v", err)
	}
	peer.expectRows(accountWithLedger, "500|0")
	h.exec(block)
	if err := h.conn.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	peer.expectRows(accountWithLedger, "500|0")
}

func TestSnapshotSQLBlockNoopTargetKeepsVersion(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("INSERT INTO ledger VALUES (1,25)")
	ledgerHandle, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(ledgerHandle) != 1 || !validRollingUndoHandle(ledgerHandle[0]) {
		t.Fatalf("expected a ledger undo handle, got %q", ledgerHandle)
	}
	h.exec("BEGIN; " + transferDebit + "; DELETE FROM ledger WHERE account_id=99; COMMIT")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	maintenance := st.(*statementImpl).conn.store
	snapshotReapTest(maintenance, h.ctx)
	assertSnapshotDataReferences(t, h, maintenance)
	peer.expectRows(accountWithLedger, "400|25")
	peer.exec("CALL redis_adbc.undo('" + ledgerHandle[0] + "')")
	peer.expectRows(accountWithLedger, "400|0")
	accountHandle, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(accountHandle) != 1 || !validRollingUndoHandle(accountHandle[0]) || accountHandle[0] == ledgerHandle[0] {
		t.Fatalf("expected a new accounts undo handle, got %q", accountHandle)
	}
	peer.exec("CALL redis_adbc.undo('" + accountHandle[0] + "')")
	peer.expectRows(accountWithLedger, "500|0")
}
