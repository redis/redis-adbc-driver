// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func managedFrame(fields, warning string, cursor int64) []byte {
	return []byte("*2\r\n%2\r\n" + keyBlob("results") + "*1\r\n%1\r\n" + keyBlob("extra_attributes") + fields + keyBlob("warning") + warning + fmt.Sprintf(":%d\r\n", cursor))
}

func TestManagedRawCursorMatchesGenericScalars(t *testing.T) {
	binary := string([]byte{'a', 0, 'b', '\r', '\n'}) + "λ"
	if !strings.ContainsRune(binary, 0) {
		t.Fatal("fixture missing zero byte")
	}
	tests := []struct {
		name, wire string
		value      any
	}{
		{"binary", keyBlob(binary), binary},
		{"large exact text", keyBlob("9007199254740993"), "9007199254740993"},
		{"decimal text", keyBlob("1000000000000000000.000000000000001"), "1000000000000000000.000000000000001"},
		{"integer", ":9007199254740993\r\n", int64(9007199254740993)},
		{"double", ",1.2345678901234567\r\n", 1.2345678901234567},
		{"negative zero", ",-0\r\n", math.Copysign(0, -1)},
		{"nan", ",nan\r\n", math.NaN()},
		{"negative nan", ",-nan\r\n", math.NaN()},
		{"infinity", ",inf\r\n", math.Inf(1)},
		{"negative infinity", ",-inf\r\n", math.Inf(-1)},
		{"null", "_\r\n", nil},
		{"null bulk", "$-1\r\n", nil},
		{"null array", "*-1\r\n", nil},
		{"bool", "#t\r\n", true},
		{"big integer", "(123456789012345678901234567890\r\n", new(big.Int)},
		{"verbatim", "=7\r\ntxt:hey\r\n", "hey"},
		{"list", "*2\r\n" + keyBlob("a") + "_\r\n", []any{"a", nil}},
		{"map", "%1\r\n" + keyBlob("nested") + keyBlob("value"), map[any]any{"nested": "value"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, lists := range []map[string]string{nil, {"v": "v"}} {
				generic := []any{map[string]any{"results": []any{map[string]any{"extra_attributes": map[string]any{"v": test.value}}}}, int64(42)}
				want, wantCursor, err := parseCursorReplyLists(generic, lists)
				if err != nil {
					t.Fatal(err)
				}
				frame := managedFrame("%1\r\n"+keyBlob("v")+test.wire, "*0\r\n", 42)
				frameCopy := append([]byte(nil), frame...)
				got, cursor, w, err := parseManagedRawCursor(frame, lists)
				if err != nil || w || cursor != wantCursor || !reflect.DeepEqual(got, want) {
					t.Fatalf("got %v cursor=%d warning=%v err=%v; want %v", got, cursor, w, err, want)
				}
				if !reflect.DeepEqual(frame, frameCopy) {
					t.Fatal("mutated owned frame")
				}
				for i := range frame {
					frame[i] = 'x'
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatal("row borrowed frame bytes")
				}
			}
		})
	}
}

func TestManagedRawCursorDuplicateFields(t *testing.T) {
	for _, last := range []string{keyBlob("last"), "_\r\n", "#f\r\n", "*1\r\n" + keyBlob("element")} {
		frame := managedFrame("%2\r\n"+keyBlob("v")+keyBlob("first")+keyBlob("v")+last, "*0\r\n", 42)
		rows, cursor, _, err := parseManagedRawCursor(frame, nil)
		if err != nil || cursor != 42 {
			t.Fatal(cursor, err)
		}
		want := aggRow{}
		if last == keyBlob("last") {
			want["v"] = "last"
		}
		if !reflect.DeepEqual(rows, []aggRow{want}) {
			t.Fatal(rows, want)
		}
	}
}

func TestManagedRawCursorWarningsAndFraming(t *testing.T) {
	for _, w := range []string{"*0\r\n", "_\r\n", "$-1\r\n", "*-1\r\n", keyBlob("None"), "*1\r\n" + keyBlob("None")} {
		_, cursor, warning, err := parseManagedRawCursor(managedFrame("%0\r\n", w, 42), nil)
		if err != nil || cursor != 42 || warning {
			t.Fatal(cursor, warning, err)
		}
	}
	for _, w := range []string{"*1\r\n_\r\n", keyBlob("partial result"), "*1\r\n" + keyBlob("Timeout limit was reached")} {
		_, cursor, warning, err := parseManagedRawCursor(managedFrame("%0\r\n", w, 42), nil)
		if err != nil || cursor != 42 || !warning {
			t.Fatal(cursor, warning, err)
		}
	}
	frame := managedFrame("%1\r\n"+keyBlob("v")+keyBlob("value"), "*0\r\n", 42)
	for end := 0; end < len(frame); end++ {
		if _, _, _, err := parseManagedRawCursor(frame[:end], nil); err == nil {
			t.Fatal("accepted truncation", end)
		}
	}
	for _, bad := range [][]byte{
		append(append([]byte(nil), frame...), []byte("trailing")...),
		managedFrame("*1\r\n"+keyBlob("odd"), "*0\r\n", 42),
		managedFrame("_\r\n", "*0\r\n", 42),
		managedFrame("%1\r\n"+keyBlob("v")+",invalid\r\n", "*0\r\n", 42),
	} {
		if _, cursor, _, err := parseManagedRawCursor(bad, nil); err == nil || cursor != 42 {
			t.Fatal("missing refusal/cleanup cursor", cursor, err)
		}
	}
}

func TestManagedRawCursorNoReplay(t *testing.T) {
	for _, test := range []struct {
		name  string
		reply []byte
		loss  error
	}{
		{name: "warning", reply: managedFrame("%0\r\n", keyBlob("partial result"), 42)},
		{name: "semantic error", reply: managedFrame("_\r\n", "*0\r\n", 42)},
		{name: "malformed", reply: []byte("*2\r\n")},
		{name: "lost reply", loss: errors.New("unknown outcome")},
		{name: "native error", reply: []byte("-NOPERM original refusal\r\n")},
		{name: "blob error", reply: []byte("!6\r\nNOPERM\r\n")},
		{name: "attributed native error", reply: []byte("|0\r\n-NOPERM original refusal\r\n")},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &rawCursorProcessor{t: t, reply: test.reply, loss: test.loss}
			c := &aggCursor{snapshot: true, node: searchConn{p}, index: "idx", cursor: 42, rawManaged: true}
			if _, err := c.next(context.Background()); err == nil {
				t.Fatal("accepted failed page")
			}
			if p.reads != 1 || p.dels != 1 || c.cursor != 0 {
				t.Fatal("replayed or leaked", p.reads, p.dels, c.cursor)
			}
		})
	}
}

func TestManagedRawEligibility(t *testing.T) {
	for _, req := range []aggRequest{{}, {meta: &tableMeta{Unmanaged: true}}, {meta: &tableMeta{Live: true}}, {meta: &tableMeta{}, listLengths: map[string]string{"list": "count"}}} {
		if req.managedRawReply() {
			t.Fatal("unsafe eligibility", req)
		}
	}
	for _, req := range []aggRequest{{meta: &tableMeta{}}, {meta: &tableMeta{}, listLengths: map[string]string{"list": "list"}}} {
		if !req.managedRawReply() {
			t.Fatal("managed request excluded")
		}
	}
}

func FuzzManagedRawCursor(f *testing.F) {
	f.Add(managedFrame("%1\r\n"+keyBlob("v")+keyBlob(string([]byte{'a', 0, 'b'})), "*0\r\n", 42))
	f.Fuzz(func(t *testing.T, frame []byte) {
		if len(frame) > 1<<20 {
			t.Skip()
		}
		_, _, _, _ = parseManagedRawCursor(frame, map[string]string{"list": "list"})
	})
}

func TestManagedRawCursorAttributes(t *testing.T) {
	// Attributes may annotate every RESP3 value, including map keys, containers,
	// row values and the cursor ID. None occupy a row/list result position.
	attr := "|1\r\n+ttl\r\n:1\r\n"
	fields := "%2\r\n" + attr + keyBlob("v") + attr + keyBlob("9007199254740993") + keyBlob("list") + attr + "*2\r\n" + attr + "_\r\n" + keyBlob("x")
	frame := managedFrame(fields, attr+"*0\r\n", 42)
	variants := [][]byte{
		append([]byte(attr), frame...),
		[]byte(strings.Replace(string(frame), "*2\r\n%2\r\n", "*2\r\n"+attr+"%2\r\n", 1)),
		[]byte(strings.Replace(string(frame), keyBlob("results"), attr+keyBlob("results"), 1)),
		[]byte(strings.Replace(string(frame), "*1\r\n%1\r\n", "*1\r\n"+attr+"%1\r\n", 1)),
		append(append(append([]byte(nil), frame[:len(frame)-5]...), []byte(attr)...), []byte(":42\r\n")...),
	}
	for _, frame := range variants {
		rows, cursor, warning, err := parseManagedRawCursor(frame, map[string]string{"list": "list"})
		if err != nil || warning || cursor != 42 || !reflect.DeepEqual(rows, []aggRow{{"v": "9007199254740993", "list": "2"}}) {
			t.Fatalf("%q: %v cursor=%d warning=%v err=%v", frame, rows, cursor, warning, err)
		}
	}
	nested := "|1\r\n+metadata\r\n" + attr + "*1\r\n" + attr + "%1\r\n+key\r\n" + attr + "+value\r\n"
	if _, cursor, _, err := parseManagedRawCursor(append([]byte(nested), frame...), map[string]string{"list": "list"}); err != nil || cursor != 42 {
		t.Fatal("nested metadata", cursor, err)
	}
	if _, _, _, err := parseManagedRawCursor(append([]byte(strings.Repeat("|0\r\n", 66)), frame...), nil); err == nil {
		t.Fatal("accepted excessive attribute nesting")
	}
}

func TestManagedRawCursorLegacyPairDuplicates(t *testing.T) {
	for _, test := range []struct {
		wire  string
		value any
	}{
		{keyBlob("last"), "last"},
		{"_\r\n", nil},
		{"#f\r\n", false},
		{"*1\r\n" + keyBlob("element"), []any{"element"}},
	} {
		for _, lists := range []map[string]string{nil, {"v": "v"}} {
			generic := []any{[]any{int64(1), []any{"v", "first", "v", test.value}}, int64(42)}
			want, _, err := parseCursorReplyLists(generic, lists)
			if err != nil {
				t.Fatal(err)
			}
			frame := []byte("*2\r\n*2\r\n:1\r\n*4\r\n" + keyBlob("v") + keyBlob("first") + keyBlob("v") + test.wire + ":42\r\n")
			got, cursor, _, err := parseManagedRawCursor(frame, lists)
			if err != nil || cursor != 42 || !reflect.DeepEqual(got, want) {
				t.Fatalf("pairs %q lists=%v: got %v cursor=%d err=%v want %v", test.wire, lists, got, cursor, err, want)
			}
		}
	}
}

type managedCleanupCursorProcessor struct {
	rawCursorProcessor
	deleted int64
}

func (p *managedCleanupCursorProcessor) Process(ctx context.Context, cmd goredis.Cmder) error {
	if cmd.Name() == "ft.cursor" && strings.EqualFold(fmt.Sprint(cmd.Args()[1]), "DEL") {
		p.deleted = cmd.Args()[3].(int64)
	}
	return p.rawCursorProcessor.Process(ctx, cmd)
}
func TestManagedRawCursorCleanupUsesRecoveredID(t *testing.T) {
	for _, test := range []struct {
		frame []byte
		want  int64
	}{
		{managedFrame("_\r\n", "*0\r\n", 99), 99},
		{managedFrame("%0\r\n", keyBlob("partial result"), 99), 99},
		{[]byte("*2\r\n"), 42},
	} {
		p := &managedCleanupCursorProcessor{rawCursorProcessor: rawCursorProcessor{t: t, reply: test.frame}}
		c := &aggCursor{snapshot: true, node: searchConn{p}, index: "idx", cursor: 42, rawManaged: true}
		if _, err := c.next(context.Background()); err == nil {
			t.Fatal("expected failure")
		}
		if p.deleted != test.want || p.reads != 1 || p.dels != 1 {
			t.Fatal("wrong cleanup or replay", p.deleted, test.want, p.reads, p.dels)
		}
	}
}

func TestManagedRawFrameReuseOwnsRowsAndBoundsRetention(t *testing.T) {
	p := &rawCursorProcessor{t: t, reply: managedFrame("%1\r\n"+keyBlob("v")+keyBlob("first"), "*0\r\n", 42)}
	c := &aggCursor{snapshot: true, node: searchConn{p}, index: "idx", cursor: 42, rawManaged: true}
	first, err := c.next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	retained := c.rawFrame
	if retained == nil || retained.Len() != 0 || retained.Cap() > managedRawRetainedBytes {
		t.Fatal("missing bounded reset buffer")
	}
	p.reply = managedFrame("%1\r\n"+keyBlob("v")+keyBlob("second"), "*0\r\n", 42)
	second, err := c.next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c.rawFrame != retained || first[0]["v"] != "first" || second[0]["v"] != "second" {
		t.Fatal("frame not reused or rows borrowed frame", first, second)
	}
	// Ordinary 10,000-row Search pages can exceed the old 1 MiB limit.
	medium := strings.Repeat("m", 6<<20)
	p.reply = managedFrame("%1\r\n"+keyBlob("v")+keyBlob(medium), "*0\r\n", 42)
	mediumRows, err := c.next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mediumBuffer := c.rawFrame
	if mediumBuffer == nil || mediumBuffer.Cap() <= 1<<20 || mediumBuffer.Cap() > managedRawRetainedBytes {
		t.Fatal("ordinary large page was not retained")
	}
	p.reply = managedFrame("%1\r\n"+keyBlob("v")+keyBlob("small after medium"), "*0\r\n", 42)
	if _, err := c.next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.rawFrame != mediumBuffer || mediumRows[0]["v"] != medium {
		t.Fatal("large page buffer not reused or rows aliased it")
	}
	large := strings.Repeat("x", managedRawRetainedBytes+1)
	p.reply = managedFrame("%1\r\n"+keyBlob("v")+keyBlob(large), "*0\r\n", 42)
	rows, err := c.next(context.Background())
	if err != nil || rows[0]["v"] != large {
		t.Fatal("large frame", err)
	}
	if c.rawFrame != nil {
		t.Fatal("retained exceptional frame")
	}
	p.reply = managedFrame("%0\r\n", "*0\r\n", 42)
	if _, err := c.next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.rawFrame == nil {
		t.Fatal("did not recreate small frame buffer")
	}
	c.close(context.Background())
	if c.rawFrame != nil || p.dels != 1 {
		t.Fatal("close retained buffer or cursor")
	}
}

func TestManagedRawPartialTransportOutcomeDiscardsFrame(t *testing.T) {
	// Even a complete-looking frame is untrusted when its command reports loss.
	p := &rawCursorProcessor{t: t, reply: managedFrame("%0\r\n", "*0\r\n", 99), loss: errors.New("unknown outcome after partial transport")}
	c := &aggCursor{snapshot: true, node: searchConn{p}, index: "idx", cursor: 42, rawManaged: true}
	rows, err := c.next(context.Background())
	if err == nil || rows != nil || p.reads != 1 || p.dels != 1 || c.rawFrame != nil {
		t.Fatal("parsed/replayed partial frame or leaked", rows, err, p.reads, p.dels)
	}
}

func TestManagedRawNativeErrorClassification(t *testing.T) {
	for _, frame := range []string{"-NOPERM original refusal\r\n", "!23\r\nNOPERM original refusal\r\n", "|0\r\n-NOPERM original refusal\r\n"} {
		err := rawSearchReplyError([]byte(frame))
		if _, ok := err.(interface{ RedisError() }); !ok || err.Error() != "NOPERM original refusal" {
			t.Fatal("lost native error class", err)
		}
	}
}

func TestManagedRawMalformedNativeErrorAttributes(t *testing.T) {
	for _, frame := range []string{"|0\r\n", "|1\r\n+key\r\n", "|-1\r\n-NOPERM refusal\r\n", "|0\r\n-NOPERM refusal\r\ntrailing"} {
		err := rawSearchReplyError([]byte(frame))
		if err == nil {
			t.Fatal("accepted malformed native error", frame)
		}
		if _, ok := err.(interface{ RedisError() }); ok {
			t.Fatal("promoted malformed frame to native refusal", err)
		}
	}
}
