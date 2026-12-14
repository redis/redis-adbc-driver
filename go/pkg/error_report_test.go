// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
//go:build driverlib

package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A context error that reaches the C boundary without the driver's mapping is
// the caller's cancellation or deadline (AdbcStatementCancel, a statement
// timeout). It is reported as CANCELLED or TIMEOUT with SQLSTATE 57014, as
// the driver maps it itself, not as UNKNOWN.
func TestBoundaryReportsBareContextErrors(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		code adbc.Status
	}{
		{"canceled", context.Canceled, adbc.StatusCancelled},
		{"deadline", context.DeadlineExceeded, adbc.StatusTimeout},
		{"wrapped canceled", fmt.Errorf("scan source keys: %w", context.Canceled), adbc.StatusCancelled},
		{"joined deadline", errors.Join(errors.New("copy rows"), context.DeadlineExceeded), adbc.StatusTimeout},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, msg, state := errorReport(c.err)
			if code != c.code || state != "57014" {
				t.Fatalf("status %v, SQLSTATE %q (%q), want %v, 57014", code, state, msg, c.code)
			}
			if want := errPrefix + c.err.Error(); msg != want {
				t.Fatalf("message %q, want %q", msg, want)
			}
		})
	}
}

// The driver's own errors keep their status, SQLSTATE and message, even when
// they describe a stopped caller, and other errors stay UNKNOWN.
func TestBoundaryKeepsOtherErrors(t *testing.T) {
	ioErr := adbc.Error{Code: adbc.StatusIO, Msg: "[redis] publication outcome unknown: context canceled"}
	copy(ioErr.SqlState[:], "58030")
	for _, c := range []struct {
		name  string
		err   error
		code  adbc.Status
		state string
		msg   string
	}{
		{"driver IO", ioErr, adbc.StatusIO, "58030", ioErr.Msg},
		{"wrapped driver IO", fmt.Errorf("execute: %w", ioErr), adbc.StatusIO, "58030", ioErr.Msg},
		{"plain", errors.New("boom"), adbc.StatusUnknown, "", errPrefix + "boom"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, msg, state := errorReport(c.err)
			if code != c.code || state != c.state || msg != c.msg {
				t.Fatalf("got %v, %q, %q, want %v, %q, %q", code, state, msg, c.code, c.state, c.msg)
			}
		})
	}
}
