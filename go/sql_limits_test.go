// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestSQLParserNestingLimit(t *testing.T) {
	const limit = 256
	for _, tc := range []struct {
		name   string
		prefix string
		open   string
		body   string
		close  string
		suffix string
	}{
		{"parentheses", "SELECT ", "(", "1", ")", ""},
		{"unary", "SELECT ", "+ ", "1", "", ""},
		{"not", "SELECT ", "NOT ", "TRUE", "", ""},
		{"case", "SELECT ", "CASE WHEN TRUE THEN ", "1", " END", ""},
		{"subquery", "", "(", "SELECT 1", ")", ""},
		{"with", "", "WITH c AS (", "SELECT 1", ") SELECT * FROM c", ""},
		{"derived table", "SELECT * FROM ", "(", "SELECT 1", ")", ""},
		{"joined table", "SELECT * FROM ", "(", "t JOIN u ON TRUE", ")", ""},
		{"grouping sets", "SELECT 1 GROUP BY ", "GROUPING SETS (", "()", ")", ""},
		{"column default", "CREATE TABLE t (c INTEGER DEFAULT ", "(", "1", ")", ")"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := func(depth int) string {
				return tc.prefix + strings.Repeat(tc.open, depth) + tc.body + strings.Repeat(tc.close, depth) + tc.suffix
			}
			if _, err := ParseScript(query(12)); err != nil {
				t.Fatalf("modest nesting: %v", err)
			}
			stmt := &statementImpl{conn: &connectionImpl{}}
			if err := stmt.SetSqlQuery(t.Context(), query(limit+1)); err != nil {
				t.Fatal(err)
			}
			checkState(t, "Prepare", stmt.Prepare(t.Context()), adbc.StatusInvalidArgument, "54001", "nesting limit")
			if err := stmt.SetSqlQuery(t.Context(), "SELECT 1"); err != nil {
				t.Fatal(err)
			}
			if err := stmt.Prepare(t.Context()); err != nil {
				t.Fatalf("prepare after rejection: %v", err)
			}
		})
	}

	// Expression and prefix descent share the same budget.
	mixed := "SELECT " + strings.Repeat("(", limit/2) + strings.Repeat("NOT ", limit/2) + "TRUE" + strings.Repeat(")", limit/2)
	_, err := ParseScript(mixed)
	checkState(t, "mixed nesting", invalidArg(err), adbc.StatusInvalidArgument, "54001", "nesting limit")

	// Sequential expressions and statements must release their nesting budget.
	if _, err := ParseScript("SELECT " + strings.Repeat("(1), ", limit) + "(1); SELECT 2"); err != nil {
		t.Fatalf("parse flat list and another statement: %v", err)
	}
}

func TestSQLParameterLimit(t *testing.T) {
	const limit = 65535
	parsed, err := ParseScript(fmt.Sprintf("SELECT $%d, ?; SELECT ?", limit))
	if err != nil {
		t.Fatal(err)
	}
	if parsed[0].NumParams != limit || parsed[1].NumParams != 1 {
		t.Fatalf("parameter counts = %d, %d, want %d, 1", parsed[0].NumParams, parsed[1].NumParams, limit)
	}

	stmt := &statementImpl{conn: &connectionImpl{sess: newSession("public")}}
	if err := stmt.SetSqlQuery(t.Context(), fmt.Sprintf("SELECT $%d", limit+1)); err != nil {
		t.Fatal(err)
	}
	_, err = stmt.GetParameterSchema(t.Context())
	checkState(t, "GetParameterSchema", err, adbc.StatusInvalidArgument, "54000", "parameter limit")
	if err := stmt.SetSqlQuery(t.Context(), "SELECT $2::BIGINT, ?"); err != nil {
		t.Fatal(err)
	}
	schema, err := stmt.GetParameterSchema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if schema.NumFields() != 2 {
		t.Fatalf("GetParameterSchema returned %d fields, want 2", schema.NumFields())
	}

	_, err = ParseScript("SELECT " + strings.Repeat("?, ", limit) + "?")
	checkState(t, "anonymous placeholders", invalidArg(err), adbc.StatusInvalidArgument, "54000", "parameter limit")
	_, err = ParseScript("SELECT $" + strings.Repeat("9", 24))
	checkState(t, "numbered placeholder outside integer range", invalidArg(err), adbc.StatusInvalidArgument, "54000", "parameter limit")

	// Validate the allocation boundary independently of the SQL parser.
	e := &executor{}
	_, err = e.parameterTypes(t.Context(), []ParsedStmt{{NumParams: limit + 1}})
	checkState(t, "parameterTypes", invalidArg(err), adbc.StatusInvalidArgument, "54000", "parameter limit")
}
