// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestArrowTextDictionaryReceiptBoundsIncludeDisjunctions(t *testing.T) {
	program := arrowTableJoinProgram{
		Fields:      []arrowTableJoinField{{Relation: 0}, {Relation: 0}, {Relation: 1}, {Relation: 1}, {Relation: 2}},
		Dimensions:  []arrowMultiJoinDimension{{Pages: 3}, {Pages: 7}},
		TextFilters: []arrowMultiJoinTextFilter{{Field: 0}, {Field: 4}},
		TextAny:     [][]arrowMultiJoinTextFilter{{{Field: 2}, {Field: 3}}, {{Field: 0}, {Field: 1}}},
	}
	build, probe := program.textDictionaryBounds(10)
	if build != 13 || probe != 3 { // 2*3 + 1*7 build leaves; 3 leaves/probe page.
		t.Fatalf("relation-aware bounds=%d/%d", build, probe)
	}
	for _, tc := range []struct {
		raw               string
		maximum, previous int64
		valid             bool
	}{
		{"13", build, 0, true}, {"13", build, 13, true}, {"14", build, 0, false},
		{"12", build, 13, false}, {"0", build, 0, false}, {"-1", build, 0, false},
		{"bad", build, 0, false}, {"9223372036854775808", build, 0, false},
		{"12", probe * 4, 0, true}, {"13", probe * 4, 0, false}, {"1", 0, 0, false},
	} {
		if _, valid := arrowTextDictionaryReceipt(tc.raw, tc.maximum, tc.previous); valid != tc.valid {
			t.Fatalf("receipt %+v accepted=%t", tc, valid)
		}
	}
	program.TextFilters = nil
	program.TextAny = [][]arrowMultiJoinTextFilter{{{Field: 2}, {Field: 3}}}
	if build, probe := program.textDictionaryBounds(10); build != 6 || probe != 0 {
		t.Fatalf("OR-only build bound=%d/%d", build, probe)
	}
	program.TextAny = [][]arrowMultiJoinTextFilter{{{Field: 0}, {Field: 1}}}
	if build, probe := program.textDictionaryBounds(10); build != 0 || probe != 2 {
		t.Fatalf("OR-only fact bound=%d/%d", build, probe)
	}
}

func TestArrowTextDictionaryReceiptLegacyAndEmptyPages(t *testing.T) {
	program := arrowTableJoinProgram{Fields: []arrowTableJoinField{{}, {Build: true}}, TextFilters: []arrowMultiJoinTextFilter{{Field: 0}, {Field: 1}}}
	if build, probe := program.textDictionaryBounds(5); build != 5 || probe != 1 {
		t.Fatalf("legacy %d/%d", build, probe)
	}
	program.Dimensions = []arrowMultiJoinDimension{{Pages: 0}}
	if build, probe := program.textDictionaryBounds(0); build != 0 || probe != 1 {
		t.Fatalf("empty build %d/%d", build, probe)
	}
}
