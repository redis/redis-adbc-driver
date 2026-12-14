//go:build unix

// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSignalProcess(t *testing.T) {
	if mode := os.Getenv("REDIS_ADBC_SIGNAL_PROCESS"); mode != "" {
		original := errors.New("operation outcome diagnostic")
		err := runWithSignals(func(ctx context.Context) error {
			fmt.Println("ready") // signal subscription is installed before operation starts
			<-ctx.Done()
			fmt.Println("canceled")
			if mode == "blocked" {
				select {}
			}
			if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
				return err
			}
			fmt.Println("cleanup complete")
			return original
		})
		var interrupted *interruption
		if !errors.As(err, &interrupted) {
			os.Exit(99)
		}
		if mode != "blocked" && !errors.Is(err, original) {
			os.Exit(98)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(interrupted.exitCode())
	}
	for _, tc := range []struct {
		name   string
		signal os.Signal
		code   int
		second bool
	}{
		{"interrupt cleanup", os.Interrupt, 130, false},
		{"terminate cleanup", syscall.SIGTERM, 143, false},
		{"second interrupt", os.Interrupt, 130, true},
		{"second terminate", syscall.SIGTERM, 143, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalProcess$")
			mode := "cleanup"
			if tc.second {
				mode = "blocked"
			}
			cmd.Env = append(os.Environ(), "REDIS_ADBC_SIGNAL_PROCESS="+mode, "REDIS_URI=")
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			lines := make(chan string, 8)
			go func() {
				defer close(lines)
				scanner := bufio.NewScanner(stdout)
				for scanner.Scan() {
					lines <- scanner.Text()
				}
			}()
			expect := func(want string) {
				t.Helper()
				select {
				case got := <-lines:
					if got != want {
						t.Fatalf("stdout = %q, want %q", got, want)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			expect("ready")
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			expect("canceled")
			if tc.second {
				if err := cmd.Process.Signal(tc.signal); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := fmt.Fprintln(stdin, "finish cleanup"); err != nil {
					t.Fatal(err)
				}
				expect("cleanup complete")
			}
			err = cmd.Wait()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.code {
				t.Fatalf("exit = %v, want %d; stderr: %s", err, tc.code, stderr.String())
			}
			want := "operation outcome diagnostic"
			if tc.second {
				want = "forced shutdown after second signal"
			}
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("missing diagnostic %q: %s", want, stderr.String())
			}
		})
	}
}
