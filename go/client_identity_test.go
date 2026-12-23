// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License").
// you may not use this file except in compliance with the License.
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"bufio"
	"context"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

func TestClientIdentityHandshake(t *testing.T) {
	for _, backend := range []string{"native", "cluster", "arrow", "arrow-retained", "arrow-execution"} {
		for _, scenario := range []string{"default", "allowed", "denied", "lost-reply"} {
			t.Run(backend+"/"+scenario, func(t *testing.T) {
				direct := strings.HasPrefix(backend, "arrow")
				db := &databaseImpl{uri: "redis://test:password@identity.test:6379"}
				mode := "managed"
				switch scenario {
				case "default":
					db.schemaOwnershipLive = true
					mode = "live"
				case "denied":
					db.schemaOwnershipLive = true
					db.foreignIndexesMode = "unmanaged"
					mode = "unmanaged"
				}
				if direct {
					db.backend = "arrow"
				}
				db.DriverInfo = driverbase.DefaultDriverInfo("Redis")
				if err := db.DriverInfo.RegisterInfoCode(adbc.InfoDriverVersion, "v1.2.3"); err != nil {
					t.Fatal(err)
				}
				if scenario == "allowed" {
					db.uri += "?disable_identity=true&identity_suffix=ignored"
					if err := db.SetOption(context.Background(), OptionStringClientIntegration, "dask"); err != nil {
						t.Fatal(err)
					}
				}
				cfg, err := db.clientConfig()
				if err != nil {
					t.Fatal(err)
				}

				socket, server := net.Pipe()
				defer server.Close()
				defer socket.Close()
				seen := make(chan string, 4)
				go func() {
					defer close(seen)
					defer server.Close()
					reader := bufio.NewReader(server)
					for {
						args, err := readRESPArray(reader)
						if err != nil {
							return
						}
						reply := "-ERR unknown command\r\n"
						switch strings.ToUpper(args[0]) {
						case "HELLO":
							reply = "%1\r\n+proto\r\n:3\r\n"
						case "FCALL_RO":
							reply = "+OK\r\n"
						case "PING":
							reply = "+PONG\r\n"
						case "CLIENT":
							if len(args) > 1 && strings.EqualFold(args[1], "SETINFO") {
								seen <- strings.Join(args, " ")
								switch {
								case scenario == "lost-reply" && args[2] == "LIB-VER":
									return
								case scenario == "denied" || scenario == "lost-reply":
									reply = "-NOPERM metadata denied\r\n"
								default:
									reply = "+OK\r\n"
								}
							}
						}
						if _, err := io.WriteString(server, reply); err != nil {
							return
						}
					}
				}()
				dialer := func(context.Context, string, string) (net.Conn, error) { return socket, nil }
				cfg.single.Dialer, cfg.cluster.Dialer = dialer, dialer
				cfg.single.MaxRetries, cfg.cluster.MaxRetries, cfg.cluster.MaxRedirects = -1, -1, -1
				cfg.cluster.ClusterSlots = func(context.Context) ([]goredis.ClusterSlot, error) {
					return []goredis.ClusterSlot{{Start: 0, End: 16383, Nodes: []goredis.ClusterNode{{Addr: cfg.single.Addr}}}}, nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				times := timeouts{read: time.Second, write: time.Second}
				client := newClient(cfg, backend == "cluster", times)
				defer client.Close()
				switch backend {
				case "arrow-retained":
					client = newRetainedSourceClient(cfg, false, times, newRetainedBudget(1<<20))
				case "arrow-execution":
					conn := &connectionImpl{store: &store{client: client}, clientCfg: cfg, timeouts: times}
					active, transport := conn.executionContext(ctx)
					defer transport.finish()
					ctx, client = active, conn.store.redis(active)
				}
				pong, err := client.Ping(ctx).Result()
				_ = client.Close()
				if scenario == "lost-reply" {
					if err == nil {
						t.Fatal("connection survived a lost SETINFO reply")
					}
				} else if err != nil || pong != "PONG" {
					t.Fatalf("PING after handshake: %q, %v", pong, err)
				}
				_ = socket.Close()
				var sent []string
				for command := range seen {
					sent = append(sent, command)
				}
				name := "adbc-redis(go-redis," + mode + ")"
				if direct {
					name = "adbc-redis(arrow," + mode + ")"
				}
				if scenario == "allowed" {
					name = strings.TrimSuffix(name, ")") + ",dask)"
				}
				want := []string{"CLIENT SETINFO LIB-NAME " + name, "CLIENT SETINFO LIB-VER v1.2.3"}
				if !slices.Equal(sent, want) {
					t.Fatalf("SETINFO commands = %v, want %v", sent, want)
				}
				conn := &connectionImpl{clientCfg: cfg}
				reported, err := conn.GetOption(ctx, OptionStringClientSetInfo)
				if want := `{"lib_name":"` + name + `","lib_version":"v1.2.3"}`; err != nil || reported != want {
					t.Fatalf("reported SETINFO = %q, %v, want %s", reported, err, want)
				}
			})
		}
	}
}

func TestClientIntegrationOption(t *testing.T) {
	ctx := context.Background()
	db := &databaseImpl{}
	if err := db.SetOption(ctx, OptionStringClientIntegration, "Airflow_2-beta"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"a b", "dask,prefect", "dagster)", "é", "ray\n"} {
		if err := db.SetOption(ctx, OptionStringClientIntegration, value); err == nil {
			t.Errorf("accepted invalid framework %q", value)
		}
	}
	if got, err := db.GetOption(ctx, OptionStringClientIntegration); err != nil || got != "Airflow_2-beta" {
		t.Fatalf("framework after rejected updates: %q, %v", got, err)
	}
	if err := db.SetOption(ctx, OptionStringClientIntegration, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetOption(ctx, OptionStringClientIntegration); err != nil || got != "" {
		t.Fatalf("framework after clearing: %q, %v", got, err)
	}
}
