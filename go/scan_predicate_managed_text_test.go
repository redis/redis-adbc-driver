// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestManagedTextScanPredicateParity(t *testing.T) {
	amountType := ColType{Kind: KindDecimal, Precision: 18, Scale: 2}
	types := map[string]ColType{"phone": typeString, "bal": amountType}
	for _, condition := range []string{
		"bal > 0.00 AND substring(phone FROM 1 FOR 2) IN ('13', 'é😀', NULL)",
		"substring(phone FROM 1 FOR 2) NOT IN ('13', 'é😀', NULL)",
		"substring(phone FROM 1 FOR 0) = ''",
		"substring(phone FROM 1 FOR 2) IN ('é😀', '�x', '')",
		"phone = 'x' OR bal > 1.0",
	} {
		statements, err := ParseScript("SELECT bal FROM customer WHERE " + condition)
		if err != nil {
			t.Fatal(err)
		}
		expr := statements[0].Stmt.(*SelectStmt).Where
		predicate := bindManagedAggregatePredicate(expr, types, nil, utcZone)
		if predicate == nil || !predicate.extended {
			t.Fatalf("predicate not bound: %s", condition)
		}
		if old := bindScanPredicate(expr, types, nil, utcZone); old != nil {
			t.Fatalf("ordinary binder unexpectedly accepted %s", condition)
		}
		for _, phone := range []Value{nullValue(typeString), stringValue(""), stringValue("13"), stringValue("130"),
			stringValue("12"), stringValue("é😀1"), stringValue("é"), stringValue("éx"), stringValue("\xffx"), stringValue("x"), stringValue("13\x00")} {
			for _, raw := range []string{"12.00", "0.00", "-1.00", "0.01", "1.01", "1.00", ""} {
				bal := nullValue(amountType)
				if raw != "" {
					bal, err = decodeStored(raw, amountType)
					if err != nil {
						t.Fatal(err)
					}
				}
				row := map[string]Value{"phone": phone, "bal": bal}
				env := &evalEnv{row: row, types: types}
				for i, name := range predicate.fields {
					predicate.values[i] = row[name]
				}
				want, evalErr := env.eval(expr)
				got, boundErr := predicate.root()
				if evalErr != nil || boundErr != nil || got.Null != want.Null || got.I != want.I {
					t.Fatalf("%s on %v: fast=%v (%v), ordinary=%v (%v)", condition, row, got, boundErr, want, evalErr)
				}
			}
		}
	}
}

func TestManagedTextScanPredicateUnsupportedShapes(t *testing.T) {
	for _, tc := range []struct {
		condition string
		phoneType ColType
	}{
		{"substring(phone FROM 1 FOR 2) = '13'", ColType{Kind: KindString, Fixed: true, Length: 8}},
		{"substring(phone FROM 1 FOR 2) = '13'", ColType{Kind: KindString, Collation: "C"}},
		{"substring(phone FROM 1 FOR 2) = '13'", ColType{Kind: KindString, Alias: "uuid"}},
		{"substring(phone FROM 1 FOR -1) = '13'", typeString},
		{"substring(phone FROM 2 FOR 2) = '13'", typeString},
		{"substring(phone FROM 1 FOR 2) = 13", typeString},
		{"substring(phone FROM 1 FOR 33) = '13'", typeString},
		{"phone = 13", typeString},
		{"bal > 'invalid'", typeString},
	} {
		statement, err := ParseScript("SELECT bal FROM customer WHERE " + tc.condition)
		if err != nil {
			t.Fatal(err)
		}
		expr := statement[0].Stmt.(*SelectStmt).Where
		types := map[string]ColType{"phone": tc.phoneType, "bal": {Kind: KindDecimal, Precision: 16, Scale: 2}}
		if got := bindManagedAggregatePredicate(expr, types, nil, utcZone); got != nil {
			t.Errorf("unsupported predicate %s on %v bound", tc.condition, tc.phoneType)
		}
	}
}
