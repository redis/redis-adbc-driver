// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
//go:build driverlib

package main

import (
	"context"
	"log/slog"
	"testing"
)

type capturedLogger struct{ logger *slog.Logger }

func (c *capturedLogger) SetLogger(logger *slog.Logger) { c.logger = logger }

// Every documented ADBC_DRIVER_REDIS_LOG_LEVEL value selects its own minimum
// level. Go switch cases do not fall through: an empty "warn" case once left
// warn at the Error default while "warning" worked (#655 template diff).
func TestLogLevelFromEnv(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		value string
		min   slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"info", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"WARN", slog.LevelWarn},
		{"warning", slog.LevelWarn},
		{"error", slog.LevelError},
	} {
		t.Run(c.value, func(t *testing.T) {
			t.Setenv(logLevelEnvVar, c.value)
			t.Setenv(logSinkEnvVar, "stderr")
			var db capturedLogger
			initLoggingFromEnv(&db)
			if db.logger == nil {
				t.Fatal("no logger configured")
			}
			if !db.logger.Enabled(ctx, c.min) || db.logger.Enabled(ctx, c.min-4) {
				t.Fatalf("%s: logger is not limited to level %s and above", c.value, c.min)
			}
		})
	}
	t.Run("unset", func(t *testing.T) {
		t.Setenv(logLevelEnvVar, "")
		var db capturedLogger
		initLoggingFromEnv(&db)
		if db.logger != nil {
			t.Fatal("logger configured without a level")
		}
	})
}
