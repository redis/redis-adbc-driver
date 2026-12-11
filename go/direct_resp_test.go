// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func TestDirectRESPReadsOneFrame(t *testing.T) {
	const frame = "|1\r\n+metadata\r\n+ignored\r\n%2\r\n+bin\r\n$3\r\na\x00b\r\n+array\r\n*3\r\n_\r\n:42\r\n#t\r\n"
	wire := &arrowSearchWire{reader: bufio.NewReader(strings.NewReader(frame + "+next\r\n"))}
	value, raw, err := wire.readDirect(true)
	want := map[any]any{"bin": "a\x00b", "array": []any{nil, int64(42), true}}
	if err != nil || !reflect.DeepEqual(value, want) || string(raw) != frame {
		t.Fatalf("reply = %#v, raw = %q, error = %v", value, raw, err)
	}
	value, raw, err = wire.readDirect(false)
	if err != nil || value != "next" || raw != nil {
		t.Fatalf("next reply = %#v, raw = %q, error = %v", value, raw, err)
	}
}

func TestDirectTransactionRequiresMulti(t *testing.T) {
	for _, tc := range []struct {
		name, multi string
		aborted     bool
	}{
		{name: "refused", multi: "-NOPERM MULTI denied\r\n"},
		{name: "conflict", multi: "+OK\r\n", aborted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(time.Second))
			wire := &arrowSearchWire{Conn: conn, reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn)}
			client := newDirectRedisClient(nil, timeouts{})
			client.fixed = wire
			server := make(chan error, 1)
			go func() {
				reader := &arrowSearchWire{reader: bufio.NewReader(peer)}
				_, _, err := reader.readDirect(false)
				if err != nil {
					server <- err
					return
				}
				if _, err = io.WriteString(peer, tc.multi); err != nil {
					server <- err
					return
				}
				if !tc.aborted {
					_, _, err = reader.readDirect(false)
					if errors.Is(err, io.EOF) {
						err = nil
					} else if err == nil {
						err = errors.New("client sent a mutation after MULTI was refused")
					}
					server <- err
					return
				}
				if _, _, err = reader.readDirect(false); err == nil {
					_, err = io.WriteString(peer, "+QUEUED\r\n")
				}
				if err == nil {
					_, _, err = reader.readDirect(false)
				}
				if err == nil {
					_, err = io.WriteString(peer, "_\r\n")
				}
				server <- err
			}()
			pipe := client.TxPipeline()
			write := pipe.Set(ctx, "key", "value", 0)
			_, err := pipe.Exec(ctx)
			if tc.aborted {
				if !errors.Is(err, goredis.TxFailedErr) || !errors.Is(write.Err(), goredis.TxFailedErr) {
					t.Fatalf("expected a WATCH conflict, got %v / %v", err, write.Err())
				}
			} else if !isDirectServerError(err) || !isDirectServerError(write.Err()) {
				t.Fatalf("expected MULTI refusal, got %v / %v", err, write.Err())
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
		})
	}
}
