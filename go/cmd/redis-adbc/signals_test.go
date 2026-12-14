// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestShutdownNormalResult(t *testing.T) {
	failure := errors.New("operation failed")
	for _, want := range []error{nil, failure} {
		calls := 0
		got := runWithShutdown(func(context.Context) error { calls++; return want }, make(chan os.Signal), time.Second)
		if got != want || calls != 1 {
			t.Fatalf("error = %v, calls = %d; want %v, 1", got, calls, want)
		}
	}
}

func TestShutdownGraceDeadline(t *testing.T) {
	release := make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(release); <-finished }()
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	got := runWithShutdown(func(ctx context.Context) error {
		defer close(finished)
		<-ctx.Done()
		var interrupted *interruption
		if !errors.As(context.Cause(ctx), &interrupted) {
			t.Error("context lost signal cause")
		}
		<-release // simulate cleanup that ignores cancellation
		return ctx.Err()
	}, signals, time.Millisecond)
	var interrupted *interruption
	if !errors.As(got, &interrupted) || interrupted.exitCode() != 130 || !strings.Contains(got.Error(), "grace period expired") {
		t.Fatalf("error = %v", got)
	}
}
