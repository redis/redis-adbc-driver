// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const shutdownGrace = 30 * time.Second

type interruption struct{ signal os.Signal }

func (e *interruption) Error() string { return fmt.Sprintf("interrupted by %s", e.signal) }
func (e *interruption) exitCode() int {
	if e.signal == os.Interrupt {
		return 130
	}
	return 143
}

// runWithSignals bounds cleanup even if an operation does not honor cancellation.
// The command is invoked exactly once; shutdown never retries a mutation.
func runWithSignals(operation func(context.Context) error) error {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	return runWithShutdown(operation, signals, shutdownGrace)
}

func runWithShutdown(operation func(context.Context) error, signals <-chan os.Signal, grace time.Duration) error {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() { done <- operation(ctx) }()
	select {
	case err := <-done:
		return err
	case sig := <-signals:
		interrupted := &interruption{signal: sig}
		cancel(interrupted)
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case err := <-done:
			// Keep acknowledged progress and uncertain-outcome diagnostics from the
			// operation, including when cancellation occurs during cleanup.
			return errors.Join(interrupted, err)
		case <-signals:
			return errors.Join(interrupted, errors.New("forced shutdown after second signal; cleanup may be incomplete"))
		case <-timer.C:
			return errors.Join(interrupted, errors.New("shutdown grace period expired; cleanup may be incomplete"))
		}
	}
}
