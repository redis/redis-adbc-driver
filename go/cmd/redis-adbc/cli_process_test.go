// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Exercise main's diagnostics and exit status, not just run's returned error.
func TestCLIProcess(t *testing.T) {
	if os.Getenv("REDIS_ADBC_CLI_PROCESS") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
				main()
				os.Exit(0)
			}
		}
		os.Exit(99)
	}
	for _, tc := range []struct {
		name       string
		args       []string
		code       int
		diagnostic string
	}{
		{"missing domain", []string{"reader-acl"}, 2, "reader-acl requires one -domain value"},
		{"long domain", []string{"reader-acl", "-domain", strings.Repeat("x", 1025)}, 2, "reader-acl requires one -domain value"},
		{"extra argument", []string{"reader-acl", "-domain", "d", "extra"}, 2, "unexpected arguments"},
		{"unknown command", []string{"not-a-command"}, 2, `unknown command "not-a-command"`},
		{"no command", nil, 2, "no command given"},
		{"unknown flag", []string{"check", "-bogus"}, 2, "flag provided but not defined: -bogus"},
		{"invalid flag value", []string{"copy", "-sample", "nope"}, 2, `invalid value "nope" for flag -sample`},
		{"command help", []string{"reader-acl", "-h"}, 0, "backend authorization domain"},
		{"help", []string{"help"}, 0, ""},
		{"success", []string{"reader-acl", "-domain", "d"}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestCLIProcess$", "--"}, tc.args...)...)
			cmd.Env = append(os.Environ(), "REDIS_ADBC_CLI_PROCESS=1", "REDIS_URI=")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			if err != nil {
				if ee, ok := err.(*exec.ExitError); ok {
					code = ee.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if code != tc.code {
				t.Errorf("exit = %d, want %d; stderr: %s", code, tc.code, stderr.String())
			}
			if tc.diagnostic != "" {
				if n := strings.Count(stderr.String(), tc.diagnostic); n != 1 {
					t.Errorf("diagnostic occurs %d times, want once: %q", n, stderr.String())
				}
			} else if stderr.Len() != 0 {
				t.Errorf("unexpected stderr: %s", stderr.String())
			}
		})
	}
}
