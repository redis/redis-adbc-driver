// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func managedInputFixture() *managedInputLayout {
	return &managedInputLayout{fields: map[string]int{"__key": 0, rowIDField: 1, "v": 2}, native: []int{-1, -1, -1}, key: 0, id: 1, columns: []int{2}, markers: []int{-1}, projection: &scanProjection{width: 2, rowID: []int{1}, columns: []projectionColumn{{column: columnMeta{Name: "v", Type: typeString}, field: "v", outputs: []int{0}, predicate: -1, decode: (columnMeta{Type: typeString}).decode}}}}
}

func TestManagedInputCursorMatchesRawFieldsAndOwnership(t *testing.T) {
	binary := string([]byte{'a', 0, 'b', '\r', '\n'}) + "λ"
	if !strings.ContainsRune(binary, 0) {
		t.Fatal("fixture has no NUL")
	}
	values := []string{keyBlob(binary), keyBlob(""), keyBlob("9007199254740993"), keyBlob("100000000000000.000000000001"), ":9007199254740993\r\n", ",-0\r\n", ",nan\r\n", ",-nan\r\n", ",inf\r\n", "_\r\n", "$-1\r\n", "*-1\r\n", "#t\r\n", "(123456789012345678901234567890\r\n", "=7\r\ntxt:hey\r\n", "*2\r\n" + keyBlob("a") + "_\r\n", "%1\r\n" + keyBlob("x") + keyBlob("y")}
	for i, value := range values {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			fields := "%4\r\n" + keyBlob("__key") + keyBlob("physical") + keyBlob(rowIDField) + keyBlob("9007199254740993") + keyBlob("v") + value + keyBlob("unused") + value
			frame := managedFrame(fields, "*0\r\n", 42)
			raw, rc, rw, re := parseManagedRawCursor(frame, nil)
			l := managedInputFixture()
			p, pc, pw, pe := parseManagedInputCursor(frame, l, nil)
			if fmt.Sprint(re) != fmt.Sprint(pe) || rc != pc || rw != pw || pe != nil {
				t.Fatalf("raw=%d %v %v; typed=%d %v %v", rc, rw, re, pc, pw, pe)
			}
			for name, slot := range l.fields {
				got, gok := p.value(p.rows[0], slot, nil)
				want, wok := raw[0][name]
				if gok != wok || got != want {
					t.Fatalf("field %s: %q/%v want %q/%v", name, got, gok, want, wok)
				}
			}
			got, want := make([]Value, 2), make([]Value, 2)
			ge, we := p.decode(p.rows[0], nil, got), l.projection.decodeInto(raw[0], want)
			if fmt.Sprint(ge) != fmt.Sprint(we) || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v/%v want %v/%v", got, ge, want, we)
			}
			for j := range frame {
				frame[j] = 'x'
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("typed result borrowed frame bytes")
			}
			p.release()
		})
	}
}

func TestManagedInputDuplicateAndMalformedReplies(t *testing.T) {
	for _, last := range []string{keyBlob("last"), "_\r\n", "#f\r\n", "*1\r\n" + keyBlob("element")} {
		frame := managedFrame("%2\r\n"+keyBlob("v")+keyBlob("first")+keyBlob("v")+last, "*0\r\n", 7)
		raw, _, _, err := parseManagedRawCursor(frame, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, _, _, err := parseManagedInputCursor(frame, managedInputFixture(), nil)
		if err != nil {
			t.Fatal(err)
		}
		got, gok := p.value(p.rows[0], 2, nil)
		want, wok := raw[0]["v"]
		if got != want || gok != wok {
			t.Fatalf("duplicate field: %q %v want %q %v", got, gok, want, wok)
		}
	}
	frames := [][]byte{nil, []byte("*1\r\n_\r\n"), managedFrame("*1\r\n"+keyBlob("v"), "*0\r\n", 19), managedFrame("%1\r\n"+keyBlob("v")+"$-2\r\n", "*0\r\n", 19), managedFrame("%1\r\n"+keyBlob("v")+"=3\r\nabc\r\n", "*0\r\n", 19), managedFrame("%1\r\n"+keyBlob("ignored")+":bad\r\n", "*0\r\n", 19), managedFrame("%0\r\n", "*1\r\n"+keyBlob("partial"), 19)}
	for _, frame := range frames {
		_, rc, rw, re := parseManagedRawCursor(frame, nil)
		_, pc, pw, pe := parseManagedInputCursor(frame, managedInputFixture(), nil)
		if fmt.Sprint(re) != fmt.Sprint(pe) || rc != pc || rw != pw {
			t.Fatalf("frame %q: raw %d/%v/%v typed %d/%v/%v", frame, rc, rw, re, pc, pw, pe)
		}
	}
}

func TestManagedInputContainerForms(t *testing.T) {
	fields := "*4\r\n" + keyBlob(rowIDField) + keyBlob("7") + keyBlob("v") + keyBlob("ok")
	frames := [][]byte{
		[]byte("*2\r\n*2\r\n:1\r\n" + fields + ":0\r\n"),
		managedFrame("%2\r\n"+keyBlob(rowIDField)+keyBlob("7")+"|1\r\n"+keyBlob("annotation")+keyBlob("x")+keyBlob("v")+keyBlob("ok"), "*0\r\n", 9),
		[]byte("*2\r\n%1\r\n" + keyBlob("results") + "*1\r\n%2\r\n" + keyBlob("extra_attributes") + "%1\r\n" + keyBlob("v") + keyBlob("first") + keyBlob("extra_attributes") + "%1\r\n" + keyBlob("v") + keyBlob("last") + ":9\r\n"),
	}
	for _, frame := range frames {
		raw, rc, rw, re := parseManagedRawCursor(frame, nil)
		p, pc, pw, pe := parseManagedInputCursor(frame, managedInputFixture(), nil)
		if fmt.Sprint(re) != fmt.Sprint(pe) || rc != pc || rw != pw {
			t.Fatalf("container parsing differs: %v %v", re, pe)
		}
		if pe != nil {
			continue
		}
		for i, row := range raw {
			for name, slot := range p.layout.fields {
				got, gok := p.value(p.rows[i], slot, nil)
				want, wok := row[name]
				if got != want || gok != wok {
					t.Fatalf("%s: %q/%v want %q/%v", name, got, gok, want, wok)
				}
			}
		}
	}
}

func TestManagedInputNativeMergeAndMissingDefaults(t *testing.T) {
	it, items := projectionFixture()
	it.fetch = []string{"id", "old_label", "qty", nullMarker("qty"), "stamp"}
	l := newManagedInputLayout(it, items)
	if l == nil {
		t.Fatal("eligible aggregate input binding refused")
	}
	for _, values := range [][]any{{"1", "9007199254740993", "a\x00b", nil, nil, "1234567890123456"}, {"2", "-9223372036854775808", nil, nil, "1", nil}, {"10", "9223372036854775807", "", nil, "", nil}, {"11", "1", nil, nil, nil, nil}, {"12", "1", "x", "-4", nil, nil}, {"bad", "1", nil, nil, nil, nil}, {"3", "bad", "x", nil, nil, nil}, {"4", "1", nil, nil, nil, "bad"}} {
		frame := managedFrame("%3\r\n"+keyBlob("__key")+keyBlob("physical")+keyBlob(rowIDField)+keyBlob("1")+keyBlob("old_label")+keyBlob("search"), "*0\r\n", 0)
		p, _, _, err := parseManagedInputCursor(frame, l, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, _, _, err := parseManagedRawCursor(frame, nil)
		if err != nil {
			t.Fatal(err)
		}
		names := append([]string{rowIDField}, it.fetch...)
		for i, v := range values {
			if text, ok := v.(string); ok {
				raw[0][names[i]] = text
			}
		}
		got, want := make([]Value, l.projection.width), make([]Value, l.projection.width)
		ge, we := p.decode(p.rows[0], values, got), l.projection.decodeInto(raw[0], want)
		if fmt.Sprint(ge) != fmt.Sprint(we) || !reflect.DeepEqual(got, want) {
			t.Fatalf("%v: got %v %v want %v %v", values, got, ge, want, we)
		}
	}
}

func TestManagedInputEligibilityAndBoundedRelease(t *testing.T) {
	for _, change := range []func(*scanIter){func(it *scanIter) { it.hashFetch = true }, func(it *scanIter) { it.residual = &Literal{V: intValue(typeInt64, 1)} }, func(it *scanIter) { it.meta.Live = true }, func(it *scanIter) { it.meta.Unmanaged = true }} {
		it, items := projectionFixture()
		change(it)
		if newManagedInputLayout(it, items) != nil {
			t.Fatal("unsupported input path selected")
		}
	}
	owner := &aggCursor{rawFrame: bytes.NewBuffer(make([]byte, 16))}
	page := &managedInputPage{owner: owner, cells: make([]managedInputCell, 1), data: []byte("private"), texts: []string{"owned"}}
	page.release()
	if owner.inputCells == nil || page.data != nil || page.texts != nil {
		t.Fatal("release did not clear owned page references")
	}
	owner.close(context.Background())
	page = &managedInputPage{owner: owner, cells: make([]managedInputCell, 1)}
	page.release()
	if owner.inputCells != nil {
		t.Fatal("release retained slots after cursor close")
	}
	owner.rawFrame = bytes.NewBuffer(nil)
	page = &managedInputPage{owner: owner, cells: make([]managedInputCell, managedRawRetainedBytes/16+1)}
	page.release()
	if owner.inputCells != nil {
		t.Fatal("oversized slot buffer retained")
	}
}

func BenchmarkManagedInputCursor(b *testing.B) {
	var fields strings.Builder
	fields.WriteString("*2\r\n%1\r\n" + keyBlob("results") + "*1000\r\n")
	for range 1000 {
		fields.WriteString("%1\r\n" + keyBlob("extra_attributes") + "%3\r\n" + keyBlob("__key") + keyBlob("physical") + keyBlob(rowIDField) + keyBlob("9007199254740993") + keyBlob("v") + keyBlob("12345.6789"))
	}
	fields.WriteString(":0\r\n")
	frame := []byte(fields.String())
	b.Run("raw-maps", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			rows, _, _, err := parseManagedRawCursor(frame, nil)
			if err != nil || len(rows) != 1000 {
				b.Fatal(err)
			}
		}
	})
	b.Run("input-slots", func(b *testing.B) {
		b.ReportAllocs()
		l := managedInputFixture()
		var cells []managedInputCell
		for range b.N {
			p, _, _, err := parseManagedInputCursor(frame, l, cells)
			if err != nil || len(p.rows) != 1000 {
				b.Fatal(err)
			}
			cells = p.cells[:0]
		}
	})
}
