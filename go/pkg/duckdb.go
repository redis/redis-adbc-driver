// Copyright (c) 2026 ADBC Drivers Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build driverlib && duckdb

package main

// #include "adbc.h"
import "C"

import (
	"errors"
	"reflect"

	redis "github.com/adbc-drivers/redis/go"
)

// RedisDuckDBValidateReadQuery uses the driver's own parser, before opening a
// connection or executing SQL. Only one SELECT (including SELECT CTEs and set
// operations) is accepted by the DuckDB scanner.
//
//export RedisDuckDBValidateReadQuery
func RedisDuckDBValidateReadQuery(query *C.char, err *C.struct_AdbcError) (code C.AdbcStatusCode) {
	defer func() {
		if e := recover(); e != nil {
			code = poison(err, "RedisDuckDBValidateReadQuery", e)
		}
	}()
	parsed, e := redis.ParseScript(C.GoString(query))
	if e != nil {
		fmtErr(err, "invalid read query: %s", e)
		return C.ADBC_STATUS_INVALID_ARGUMENT
	}
	if e := validateDuckDBReadStatement(parsed); e != nil {
		setErr(err, e.Error())
		return C.ADBC_STATUS_INVALID_ARGUMENT
	}
	return C.ADBC_STATUS_OK
}

func validateDuckDBReadStatement(parsed []redis.ParsedStmt) error {
	if len(parsed) == 1 {
		if sel, ok := parsed[0].Stmt.(*redis.SelectStmt); ok {
			if containsModifyingCTE(reflect.ValueOf(sel)) {
				return errors.New("redis_adbc_scan does not allow data-modifying CTEs")
			}
			return nil
		}
	}
	return errors.New("redis_adbc_scan requires exactly one SELECT statement")
}

// Walk the freshly parsed AST, including subqueries in expressions and set
// operands. Unexported fields are planner state rather than SQL syntax.
func containsModifyingCTE(node reflect.Value) bool {
	switch node.Kind() {
	case reflect.Pointer, reflect.Interface:
		return !node.IsNil() && containsModifyingCTE(node.Elem())
	case reflect.Slice, reflect.Array:
		for i := range node.Len() {
			if containsModifyingCTE(node.Index(i)) {
				return true
			}
		}
	case reflect.Struct:
		if cte, ok := node.Interface().(redis.CTE); ok && cte.Statement != nil {
			return true
		}
		for i := range node.NumField() {
			if node.Type().Field(i).IsExported() && containsModifyingCTE(node.Field(i)) {
				return true
			}
		}
	}
	return false
}
