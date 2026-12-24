// Copyright (c) 2026 ADBC Drivers Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build driverlib && duckdb

package main

import (
	"testing"

	redis "github.com/adbc-drivers/redis/go"
)

func TestDuckDBReadStatementAcceptsReadOnlyQueries(t *testing.T) {
	for _, query := range []string{
		"SELECT 1",
		"WITH numbers AS (SELECT 1 AS n) SELECT n FROM numbers UNION ALL SELECT 2",
		"SELECT (WITH numbers AS (SELECT 1 AS n) SELECT n FROM numbers)",
		"SELECT 'DELETE' AS label",
	} {
		parsed, err := redis.ParseScript(query)
		if err != nil {
			t.Fatalf("parse %q: %v", query, err)
		}
		if err := validateDuckDBReadStatement(parsed); err != nil {
			t.Errorf("validate %q: %v", query, err)
		}
	}
}

func TestDuckDBReadStatementRejectsModifyingCTEs(t *testing.T) {
	modifying := &redis.SelectStmt{With: []redis.CTE{{Statement: &redis.DeleteStmt{}}}}
	for _, tc := range []struct {
		name string
		stmt *redis.SelectStmt
	}{
		{"outer with", modifying},
		{"nested with", &redis.SelectStmt{With: []redis.CTE{{Select: modifying}}}},
		{"derived table", &redis.SelectStmt{FromSelect: modifying}},
		{"set operand", &redis.SelectStmt{SetOp: &redis.SetOperation{Left: &redis.SelectStmt{}, Right: modifying}}},
		{"scalar subquery", &redis.SelectStmt{Items: []redis.SelectItem{{Expr: &redis.Subquery{Select: modifying}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDuckDBReadStatement([]redis.ParsedStmt{{Stmt: tc.stmt}})
			if err == nil || err.Error() != "redis_adbc_scan does not allow data-modifying CTEs" {
				t.Fatalf("expected the data-modifying CTE error, got %v", err)
			}
		})
	}
}
