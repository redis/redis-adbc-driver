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

func TestSnapshotSQLBlockRejectsOtherTablesAndUnsupportedWrites(t *testing.T) {
	h, peer := sqlBlockAccounts(t)
	h.exec("CREATE TABLE other(v INTEGER)")
	h.exec("CREATE TEMP TABLE scratch(v INTEGER)")
	for _, sql := range []string{
		"INSERT INTO scratch VALUES (1)", "TRUNCATE accounts", "INSERT INTO other VALUES (1)",
	} {
		h.exec("BEGIN; " + transferDebit)
		if err := h.execErr(sql); !isStatus(err, adbc.StatusNotImplemented) {
			t.Fatalf("unsupported write %q: %v", sql, err)
		}
		h.exec("ROLLBACK")
		peer.expectRows(accountBalances, "500", "300")
	}
	h.expectRows("SELECT COUNT(*) FROM scratch", "0")
	h.expectRows("SELECT COUNT(*) FROM other", "0")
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
