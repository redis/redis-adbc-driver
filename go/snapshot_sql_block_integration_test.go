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

func commitSQLBlockUndo(t *testing.T, h *sqlHarness) string {
	t.Helper()
	h.exec("BEGIN; " + transferDebit + "; " + insertLedger)
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	planned, err := st.(adbc.StatementExecuteSchemaWithContext).ExecuteSchema(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows, schema := h.query("COMMIT")
	if !planned.Equal(schema) {
		t.Fatalf("planned COMMIT schema %v differs from the result %v", planned, schema)
	}
	if len(rows) != 1 || schema.NumFields() != 1 || schema.Field(0).Name != "undo_handle" {
		t.Fatalf("expected one undo handle from COMMIT, got %v with schema %v", rows, schema)
	}
	if _, keys, ok := decodeGroupUndoHandle(rows[0]); !ok || len(keys) != 2 {
		t.Fatalf("expected handle for two tables, got %q", rows)
	}
	return rows[0]
}

func TestSnapshotSQLBlockUndoMultipleTables(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("CREATE TABLE unrelated(v INTEGER)")
	handle := commitSQLBlockUndo(t, h)
	h.expectRows("SHOW redis_adbc.undo_handle", handle)
	peer.expectRows(accountWithLedger, "400|-100")
	peer.exec("INSERT INTO unrelated VALUES (7)")
	peer.exec("CALL redis_adbc.undo('" + handle + "')")
	h.expectRows(accountWithLedger, "500|0")
	h.expectRows("SELECT v FROM unrelated", "7")
	if err := h.execErr("CALL redis_adbc.undo('" + handle + "')"); sqlState(err) != "40001" {
		t.Fatalf("reused group handle: %v", err)
	}
}

func TestSnapshotSQLBlockUndoMultipleTablesConflict(t *testing.T) {
	for _, tc := range []struct{ name, peerWrite, want string }{
		{"accounts", "UPDATE accounts SET balance=510 WHERE id=1", "510|-100"},
		{"ledger", "INSERT INTO ledger VALUES (1,25)", "400|-75"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, peer := sqlBlockAccountsAndLedger(t)
			handle := commitSQLBlockUndo(t, h)
			peer.exec(tc.peerWrite)
			if err := h.execErr("CALL redis_adbc.undo('" + handle + "')"); sqlState(err) != "40001" {
				t.Fatalf("stale group handle: %v", err)
			}
			peer.expectRows(accountWithLedger, tc.want)
		})
	}
}

func TestSnapshotSQLBlockUndoDisallowsPartialHandle(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	handle := commitSQLBlockUndo(t, h)
	commit, keys, _ := decodeGroupUndoHandle(handle)
	partial := rollingUndoHandle(&snapshotScope{id: commit, undoTarget: keys[0]})
	if err := peer.execErr("CALL redis_adbc.undo('" + partial + "')"); sqlState(err) != "40001" {
		t.Fatalf("partial group handle: %v", err)
	}
	peer.expectRows(accountWithLedger, "400|-100")
	peer.exec("CALL redis_adbc.undo('" + handle + "')")
	peer.expectRows(accountWithLedger, "500|0")
}

func TestSnapshotSQLBlockUndoPublicationRace(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	handle := commitSQLBlockUndo(t, h)
	peer.exec("BEGIN; INSERT INTO ledger VALUES (1,25)")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	hook := &snapshotUndoPublishHook{before: func() {
		peer.exec("COMMIT")
	}}
	addTestHook(st.(*statementImpl).conn.store.client, hook)
	if err := h.execErr("CALL redis_adbc.undo('" + handle + "')"); !hook.fired.Load() || sqlState(err) != "40001" {
		t.Fatalf("group undo publication race: %v", err)
	}
	peer.expectRows(accountWithLedger, "400|-75")
}

func TestSnapshotSQLBlockRollbackToSavepoint(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; " + insertLedger + "; SAVEPOINT first")
	h.exec("UPDATE accounts SET balance=balance-50 WHERE id=1")
	h.exec("INSERT INTO ledger VALUES (1,-50)")
	h.expectRows(accountWithLedger, "350|-150")
	peer.expectRows(accountWithLedger, "500|0")
	h.exec("ROLLBACK WORK TO SAVEPOINT first")
	h.expectRows(accountWithLedger, "400|-100")

	// The savepoint is reusable, including after a failed SQL statement.
	h.exec("UPDATE accounts SET balance=balance-10 WHERE id=1")
	if err := h.execErr("INSERT INTO ledger VALUES (1,0)"); sqlState(err) != stateCheck {
		t.Fatalf("expected ledger check failure, got %v", err)
	}
	h.exec("ROLLBACK TO first")
	rows, _ := h.query("COMMIT")
	if len(rows) != 1 || !isGroupUndoHandle(rows[0]) {
		t.Fatalf("expected undo handle for the surviving writes, got %q", rows)
	}
	peer.expectRows(accountWithLedger, "400|-100")
	peer.exec("CALL redis_adbc.undo('" + rows[0] + "')")
	peer.expectRows(accountWithLedger, "500|0")
}

func TestSnapshotSQLBlockSavepointConflicts(t *testing.T) {
	t.Run("surviving target", func(t *testing.T) {
		h, peer := sqlBlockAccountsAndLedger(t)
		h.exec("BEGIN; " + transferDebit + "; " + insertLedger + "; SAVEPOINT checkpoint")
		h.exec("UPDATE accounts SET balance=399 WHERE id=1")
		peer.exec("INSERT INTO ledger VALUES (1,25)")
		h.exec("ROLLBACK TO checkpoint")
		if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
			t.Fatalf("expected stale commit, got %v", err)
		}
		peer.expectRows(accountWithLedger, "500|25")
	})
	t.Run("discarded target", func(t *testing.T) {
		h, peer := sqlBlockAccountsAndLedger(t)
		h.exec("BEGIN; " + transferDebit + "; SAVEPOINT checkpoint; " + insertLedger)
		peer.exec("INSERT INTO ledger VALUES (1,25)")
		h.exec("ROLLBACK TO checkpoint; COMMIT")
		peer.expectRows(accountWithLedger, "400|25")
	})
}

func TestSnapshotSQLBlockNestedSavepoints(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; SAVEPOINT start; " + transferDebit + "; SAVEPOINT nested; " + insertLedger)
	h.exec("ROLLBACK TO nested")
	h.expectRows(accountWithLedger, "400|0")
	h.exec("ROLLBACK TO start")
	h.expectRows(accountWithLedger, "500|0")
	if err := h.execErr("ROLLBACK TO nested"); sqlState(err) != "3B001" {
		t.Fatalf("expected discarded savepoint to be unknown, got %v", err)
	}
	h.exec("ROLLBACK TO start; " + transferDebit + "; " + insertLedger + "; COMMIT")
	peer.expectRows(accountWithLedger, "400|-100")
}

func TestSnapshotSQLBlockSavepointCommitWorkingCopy(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("CREATE TABLE unrelated(v INTEGER)")
	h.exec("BEGIN; " + transferDebit + "; " + insertLedger + "; SAVEPOINT checkpoint")
	h.exec("UPDATE accounts SET balance=399 WHERE id=1")
	peer.exec("INSERT INTO unrelated VALUES (7)")
	h.exec("COMMIT")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	maintenance := st.(*statementImpl).conn.store
	snapshotReapTest(maintenance, h.ctx)
	assertSnapshotDataReferences(t, h, maintenance)
	peer.expectRows(accountWithLedger, "399|-100")
	peer.expectRows("SELECT v FROM unrelated", "7")
}

func TestSnapshotSQLBlockReleaseSavepointKeepsWrites(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; SAVEPOINT before_ledger; " + insertLedger)
	h.exec("SAVEPOINT after_ledger; UPDATE accounts SET balance=399 WHERE id=1")
	h.exec("RELEASE SAVEPOINT before_ledger")
	h.expectRows(accountWithLedger, "399|-100")
	peer.expectRows(accountWithLedger, "500|0")
	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "399|-100")
}

func TestSnapshotSQLBlockReleaseSavepointKeepsConflictChecks(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; SAVEPOINT before_ledger; " + insertLedger)
	h.exec("RELEASE before_ledger")
	peer.exec("INSERT INTO ledger VALUES (1,25)")
	if err := h.execErr("COMMIT"); sqlState(err) != "40001" {
		t.Fatalf("commit after competing ledger write: %v", err)
	}
	peer.expectRows(accountWithLedger, "500|25")
}

func TestSnapshotSQLBlockReleaseSavepointPreservesOlderNames(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; SAVEPOINT outer_point; SAVEPOINT same_name")
	h.exec("SAVEPOINT same_name; " + insertLedger + "; SAVEPOINT nested_point")
	h.exec("RELEASE same_name") // Drops the most recent same_name and nested_point.
	h.expectRows(accountWithLedger, "400|-100")
	if err := h.execErr("ROLLBACK TO nested_point"); sqlState(err) != "3B001" {
		t.Fatalf("expected nested savepoint to be unknown, got %v", err)
	}
	h.exec("ROLLBACK TO same_name") // Older same_name is still available.
	h.exec("RELEASE same_name; ROLLBACK TO outer_point; COMMIT")
	peer.expectRows(accountWithLedger, "400|0")
}

func TestSnapshotSQLBlockReleaseSavepointRetainsActiveCheckpoint(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; SAVEPOINT checkpoint; RELEASE checkpoint")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	conn := st.(*statementImpl).conn
	pin := conn.sess.blockWorkspace.scope.pin.token
	h.exec(insertLedger) // Continues from the sealed checkpoint after its last name was released.
	exists, err := conn.store.client.HExists(h.ctx, snapshotCatalogKey, "p:"+pin).Result()
	if err != nil || exists {
		t.Fatalf("released checkpoint lease still held: exists=%v, err=%v", exists, err)
	}
	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "400|-100")
}

func TestSnapshotSQLBlockReleaseSavepointInFailedBlock(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN; " + transferDebit + "; SAVEPOINT checkpoint")
	if err := h.execErr("INSERT INTO ledger VALUES (1,0)"); sqlState(err) != stateCheck {
		t.Fatalf("expected ledger constraint failure, got %v", err)
	}
	if err := h.execErr("RELEASE checkpoint"); sqlState(err) != "25P02" {
		t.Fatalf("expected failed transaction state, got %v", err)
	}
	h.exec("ROLLBACK TO checkpoint; RELEASE checkpoint; COMMIT")
	peer.expectRows(accountWithLedger, "400|0")
}

func TestSnapshotSQLBlockReleaseSavepointReadCommittedRefresh(t *testing.T) {
	h, peer := sqlBlockAccountsAndLedger(t)
	h.exec("BEGIN ISOLATION LEVEL READ COMMITTED; " + transferDebit + "; SAVEPOINT checkpoint; RELEASE checkpoint")
	peer.exec("INSERT INTO ledger VALUES (1,25)")
	h.expectRows(accountWithLedger, "400|25")
	h.exec(insertLedger)
	peer.expectRows(accountWithLedger, "500|25")
	h.exec("COMMIT")
	peer.expectRows(accountWithLedger, "400|-75")
}
