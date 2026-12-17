package main

import (
	"testing"
)

func TestSegmentFixtureRoundTripPreservesFieldValues(t *testing.T) {
	f := dataset(1050)
	want := f
	want.Rows = f.Rows[900:]
	want.Expected = f.Expected[900:]
	data, err := segmentPayload(f, 900, 1050)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := segmentDecode(f, 150, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := validate(want, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := segmentDecode(f, 149, data); err == nil {
		t.Fatal("accepted unexpected projection row count")
	}
}
