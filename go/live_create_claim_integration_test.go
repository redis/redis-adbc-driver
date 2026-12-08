// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Live creation on one new prefix is fenced (#761): see live_create_claim.go.

// liveClaimHarness is liveSchemaHarness with schema app and a way to open more
// live connections to the same database.
func liveClaimHarness(t *testing.T) (*sqlHarness, *goredis.Client, func() *sqlHarness) {
	t.Helper()
	h, raw, db := newSnapshotHarness(t)
	skipFlexRefusal(t, h.isFlex(), h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"), "live HASH tables")
	setConnOption(t, h, OptionStringSchemaOwnership, "live")
	h.exec("CREATE SCHEMA app")
	open := func() *sqlHarness {
		t.Helper()
		conn, err := db.Open(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		other := &sqlHarness{t: t, ctx: h.ctx, conn: conn}
		setConnOption(t, other, OptionStringLiveTables, "true")
		setConnOption(t, other, OptionStringSchemaOwnership, "live")
		return other
	}
	return h, raw, open
}

// liveClaimPause blocks one connection's command, before or after it runs,
// until released.
type liveClaimPause struct {
	snapshotHook
	match   func(goredis.Cmder) bool
	after   bool
	once    sync.Once
	reached chan struct{}
	release chan struct{}
	onReach func()
}

func newLiveClaimPause(match func(goredis.Cmder) bool, after bool) *liveClaimPause {
	return &liveClaimPause{match: match, after: after, reached: make(chan struct{}), release: make(chan struct{})}
}

func (p *liveClaimPause) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		hit := p.match(cmd)
		pause := func() {
			p.once.Do(func() {
				if p.onReach != nil {
					p.onReach()
				}
				close(p.reached)
				<-p.release
			})
		}
		if hit && !p.after {
			pause()
		}
		err := next(ctx, cmd)
		if hit && p.after && err == nil {
			pause()
		}
		return err
	}
}

func fcallOf(body string) func(goredis.Cmder) bool {
	name := redisFunctionName(body)
	return func(cmd goredis.Cmder) bool {
		args := cmd.Args()
		return len(args) > 1 && strings.EqualFold(fmt.Sprint(args[0]), "FCALL") && fmt.Sprint(args[1]) == name
	}
}

func sqlStateOf(err error) string {
	var ae adbc.Error
	if errors.As(err, &ae) {
		return string(ae.SqlState[:])
	}
	return ""
}

func expectLiveTables(t *testing.T, h *sqlHarness, want ...string) {
	t.Helper()
	h.expectRows("SELECT table_name FROM information_schema.tables WHERE table_schema='app' ORDER BY table_name", want...)
}

func expectNoClaim(t *testing.T, raw *goredis.Client, prefix string) {
	t.Helper()
	if v, err := raw.HGet(context.Background(), liveCreationClaims, prefix).Result(); err != goredis.Nil {
		t.Fatalf("claim on %q remains: %q %v", prefix, v, err)
	}
}

// Before the fix, both creators passed their prefix checks before either
// registered, and both tables were created on race:.
func TestLiveCreateRechecksAfterReservation(t *testing.T) {
	h, raw, open := liveClaimHarness(t)
	a, b := open(), open()
	// The reservation, or the one before #761 (which took no claim).
	created, schemaReserve := fcallOf(liveCreateReserveLua), fcallOf(liveSchemaReserveLua)
	pause := newLiveClaimPause(func(cmd goredis.Cmder) bool { return created(cmd) || schemaReserve(cmd) }, false)
	addTestHook(liveSchemaStore(t, a).client, pause)
	done := make(chan error, 1)
	go func() { done <- a.execErr("CREATE TABLE app.a (x TEXT) WITH (prefix = 'race:')") }()
	<-pause.reached // a passed its checks and has not reserved
	b.exec("CREATE TABLE app.b (x TEXT) WITH (prefix = 'race:')")
	close(pause.release)
	err := <-done
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusInvalidState || !strings.Contains(err.Error(), "already covers prefix") {
		t.Fatalf("second creator on race: was not refused after reserving: %v", err)
	}
	expectLiveTables(t, h, "b")
	st := liveSchemaStore(t, h)
	ref, _, err := st.liveSchemaRef(h.ctx, "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.readLiveRecord(h.ctx, ref, "a"); !errors.As(err, &ae) || ae.Code != adbc.StatusNotFound {
		t.Fatalf("refused creator left a registration: %v", err)
	}
	expectNoClaim(t, raw, "race:")
	// Only b's index covers race:.
	var covering []string
	names, err := raw.Do(h.ctx, "FT._LIST").StringSlice()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		info := indexInfoOf(raw.Do(h.ctx, "FT.INFO", name).Val())
		for _, p := range info.prefixes {
			if prefixesOverlap(p, "race:") {
				covering = append(covering, name)
			}
		}
	}
	if len(covering) != 1 {
		t.Fatalf("indexes covering race: %v", covering)
	}
}

func TestLiveCreateClaimRefusesOverlap(t *testing.T) {
	h, raw, open := liveClaimHarness(t)
	a, b := open(), open()
	pause := newLiveClaimPause(fcallOf(liveCreateReserveLua), true)
	addTestHook(liveSchemaStore(t, a).client, pause)
	done := make(chan error, 1)
	go func() { done <- a.execErr("CREATE TABLE app.a (x TEXT) WITH (prefix = 'race:')") }()
	<-pause.reached // a holds its claim and has created nothing
	if v := raw.HGet(h.ctx, liveCreationClaims, "race:").Val(); !strings.Contains(v, " "+liveIndexPrefix) {
		t.Fatalf("claim %q", v)
	}
	for _, prefix := range []string{"race:", "race:sub:", "rac"} {
		err := b.execErr(fmt.Sprintf("CREATE TABLE app.b (x TEXT) WITH (prefix = '%s')", prefix))
		if sqlStateOf(err) != stateObjectInUse || !strings.Contains(err.Error(), "another live table creation claims") {
			t.Fatalf("creation on %q during a's claim: %v", prefix, err)
		}
	}
	// A claim blocks only overlapping prefixes.
	b.exec("CREATE TABLE app.other (x TEXT) WITH (prefix = 'racer:')")
	close(pause.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	expectLiveTables(t, h, "a", "other")
	expectNoClaim(t, raw, "race:")
	expectNoClaim(t, raw, "racer:")
	if n := raw.HLen(h.ctx, liveCreationClaims).Val(); n != 0 {
		t.Fatalf("%d claims remain", n)
	}
}

func TestLiveCreateClaimLostBeforePublication(t *testing.T) {
	h, raw, open := liveClaimHarness(t)
	a := open()
	pause := newLiveClaimPause(fcallOf(liveCreatePublishLua), false)
	pause.onReach = func() {
		// The claim expired and another creation took it.
		if err := raw.HSet(context.Background(), liveCreationClaims, "race:", "1 "+liveIndexPrefix+"another").Err(); err != nil {
			t.Error(err)
		}
	}
	close(pause.release)
	addTestHook(liveSchemaStore(t, a).client, pause)
	err := a.execErr("CREATE TABLE app.a (x TEXT) WITH (prefix = 'race:')")
	if sqlStateOf(err) != "40001" || !strings.Contains(err.Error(), "expired and was taken") {
		t.Fatalf("publication without the claim: %v", err)
	}
	st := liveSchemaStore(t, h)
	ref, _, err := st.liveSchemaRef(h.ctx, "app")
	if err != nil {
		t.Fatal(err)
	}
	_, r, err := st.readLiveRecord(h.ctx, ref, "a")
	if err != nil || r.State != "building" {
		t.Fatalf("registration after refused publication: %+v %v", r, err)
	}
	if v := raw.HGet(h.ctx, liveCreationClaims, "race:").Val(); v != "1 "+liveIndexPrefix+"another" {
		t.Fatalf("the other creation's claim changed: %q", v)
	}
	// The building registration and its index are removable.
	h.exec("DROP TABLE app.a")
	expectIndexGone(t, raw, r.Meta.index())
	expectLiveTables(t, h)
}

func TestLiveCreateClaimExpiry(t *testing.T) {
	h, raw, _ := liveClaimHarness(t)
	ctx := h.ctx
	abandoned := "1 " + liveIndexPrefix + "abandoned"
	if err := raw.HSet(ctx, liveCreationClaims, "race:", abandoned, "unrelated:", abandoned).Err(); err != nil {
		t.Fatal(err)
	}
	// An expired overlapping claim is replaced; an unrelated one stays.
	h.exec("CREATE TABLE app.a (x TEXT) WITH (prefix = 'race:')")
	expectNoClaim(t, raw, "race:")
	if raw.HGet(ctx, liveCreationClaims, "unrelated:").Val() != abandoned {
		t.Fatal("unrelated expired claim was removed")
	}
	// An unexpired claim refuses overlapping prefixes only.
	live := fmt.Sprintf("%d %sother", time.Now().Add(time.Minute).UnixMilli(), liveIndexPrefix)
	if err := raw.HSet(ctx, liveCreationClaims, "busy:", live).Err(); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"busy:", "busy:x:", "bu"} {
		err := h.execErr(fmt.Sprintf("CREATE TABLE app.b (x TEXT) WITH (prefix = '%s')", prefix))
		if sqlStateOf(err) != stateObjectInUse {
			t.Fatalf("creation on %q under an unexpired claim: %v", prefix, err)
		}
	}
	h.exec("CREATE TABLE app.c (x TEXT) WITH (prefix = 'bus:')")
	if raw.HGet(ctx, liveCreationClaims, "busy:").Val() != live {
		t.Fatal("unexpired claim changed")
	}
	expectLiveTables(t, h, "a", "c")
}

// Racing creators on one prefix, and on overlapping prefixes: exactly one
// succeeds each time, and the others leave no registration or claim.
func TestLiveCreateConcurrentPrefix(t *testing.T) {
	h, raw, open := liveClaimHarness(t)
	const creators = 8
	conns := make([]*sqlHarness, creators)
	for i := range conns {
		conns[i] = open()
	}
	for round, prefixes := range [][]string{{"race:"}, {"ov:", "ov:a:"}} {
		start := make(chan struct{})
		errs := make([]error, creators)
		var wg sync.WaitGroup
		for i, conn := range conns {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[i] = conn.execErr(fmt.Sprintf("CREATE TABLE app.t%d_%d (x TEXT) WITH (prefix = '%s')", round, i, prefixes[i%len(prefixes)]))
			}()
		}
		close(start)
		wg.Wait()
		succeeded := 0
		for i, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case sqlStateOf(err) == stateObjectInUse, strings.Contains(err.Error(), "already covers"):
				t.Logf("round %d creator %d refused: %v", round, i, err)
			default:
				t.Fatalf("round %d creator %d: unexpected error %v", round, i, err)
			}
		}
		if succeeded != 1 {
			t.Fatalf("round %d: %d creators succeeded on %v", round, succeeded, prefixes)
		}
		for _, p := range prefixes {
			expectNoClaim(t, raw, p)
		}
	}
	h.expectRows("SELECT count(*) FROM information_schema.tables WHERE table_schema='app'", "2")
	st := liveSchemaStore(t, h)
	ref, _, err := st.liveSchemaRef(h.ctx, "app")
	if err != nil {
		t.Fatal(err)
	}
	if n := raw.HLen(h.ctx, ref.registry()).Val(); n != 2 {
		t.Fatalf("%d registrations remain", n)
	}
}

// Arrow creation now also refuses a prefix another live table covers.
func TestLiveArrowCreateRefusesLivePrefix(t *testing.T) {
	h, raw, _ := liveClaimHarness(t)
	h.exec("CREATE TABLE app.a (x TEXT) WITH (prefix = 'liveapp:')")
	st, _ := unmanagedArrowInput(t, h, liveSchema, adbc.OptionValueIngestModeCreate, []string{"liveapp:one"}, []int64{1})
	setLiveSource(t, h, st, unmanagedIngestSource{Prefix: "liveapp:"})
	if _, err := st.ExecuteUpdate(h.ctx); err == nil || !strings.Contains(err.Error(), "already covers prefix") {
		t.Fatalf("Arrow creation on another live table's prefix: %v", err)
	}
	if raw.Exists(h.ctx, "liveapp:one").Val() != 0 {
		t.Fatal("refused creation wrote a row")
	}
	if _, _, err := liveSchemaStore(t, h).readLiveRecord(h.ctx, liveRef{schema: liveSchema}, "live"); err == nil {
		t.Fatal("refused Arrow creation left a registration")
	}
	expectNoClaim(t, raw, "liveapp:")
}
