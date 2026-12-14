// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestCompareDecimalCoefficients(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		want              int
	}{
		{"signed", "-1.25", "1.25", -1},
		{"negative", "-2.10", "-2.01", -1},
		{"zero", "0.00", "-0.00", 0},
		{"tie", "99.25", "99.25", 0},
		{"wide", "999999999999999999999999999999999999.98", "999999999999999999999999999999999999.99", -1},
		{"mixed scale tie", "-123.4", "-123.4000", 0},
		{"mixed scale order", "123.401", "123.40", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left, leftScale, err := parseDecimal(tc.left)
			if err != nil {
				t.Fatal(err)
			}
			right, rightScale, err := parseDecimal(tc.right)
			if err != nil {
				t.Fatal(err)
			}
			a, b := decimalValue(left, 38, leftScale), decimalValue(right, 38, rightScale)
			if got, ok := compareValues(a, b); !ok || got != tc.want {
				t.Fatalf("compare %s and %s = %d, %t; want %d", tc.left, tc.right, got, ok, tc.want)
			}
			if got, ok := compareValues(b, a); !ok || got != -tc.want {
				t.Fatalf("compare %s and %s = %d, %t; want %d", tc.right, tc.left, got, ok, -tc.want)
			}
		})
	}
}
