// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// This synthetic RESP3 endpoint measures the real go-redis frame reader and
// driver decoder together, including frame materialization. No Redis is used.
func managedReplyBenchmarkClient(b *testing.B, frame []byte) *goredis.Client {
	b.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	client := goredis.NewClient(&goredis.Options{Addr: listener.Addr().String(), Protocol: 3, DisableIdentity: true, PoolSize: 1})
	b.Cleanup(func() { _ = client.Close(); _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for {
			args, err := readRESPArray(reader)
			if err != nil {
				return
			}
			var reply []byte
			switch strings.ToUpper(args[0]) {
			case "HELLO":
				reply = []byte("%1\r\n+proto\r\n:3\r\n")
			case "PING":
				reply = []byte("+PONG\r\n")
			case "FT.AGGREGATE", "FT.CURSOR":
				reply = frame
			default:
				reply = []byte("+OK\r\n")
			}
			if _, err = conn.Write(reply); err != nil {
				return
			}
		}
	}()
	if err := client.Ping(context.Background()).Err(); err != nil {
		b.Fatal(err)
	}
	return client
}

func BenchmarkManagedReplyTransport(b *testing.B) {
	for _, width := range []int{3, 16} {
		var body strings.Builder
		body.WriteString("*2\r\n%2\r\n" + keyBlob("warning") + "*0\r\n" + keyBlob("results") + "*1000\r\n")
		for range 1000 {
			body.WriteString("%2\r\n" + keyBlob("values") + "*0\r\n" + keyBlob("extra_attributes") + fmt.Sprintf("%%%d\r\n", width))
			for col := range width {
				body.WriteString(keyBlob(fmt.Sprintf("c%d", col)) + keyBlob("123456789.0123456789"))
			}
		}
		body.WriteString(":42\r\n")
		frame := []byte(body.String())
		for _, mode := range []string{"generic", "raw", "stream-reused"} {
			b.Run(fmt.Sprintf("columns=%d/%s", width, mode), func(b *testing.B) {
				client := managedReplyBenchmarkClient(b, frame)
				ctx := context.Background()
				cursor := &aggCursor{node: searchConn{client}}
				b.ReportAllocs()
				b.SetBytes(int64(len(frame)))
				b.ResetTimer()
				for b.Loop() {
					var rows []aggRow
					var err error
					switch mode {
					case "generic":
						var reply any
						reply, err = client.Do(ctx, "FT.AGGREGATE", "idx", "*").Result()
						if err == nil {
							rows, _, err = parseCursorReply(reply)
						}
					case "raw":
						var raw []byte
						raw, err = (searchConn{client}).raw(ctx, "FT.AGGREGATE", "idx", "*")
						if err == nil {
							rows, _, _, err = parseManagedRawCursor(raw, nil)
						}
					case "stream-reused":
						var raw []byte
						raw, err = cursor.readRawFrame(ctx, "FT.AGGREGATE", "idx", "*")
						if err == nil {
							rows, _, _, err = parseManagedRawCursor(raw, nil)
						}
						cursor.releaseRawFrame()
					}
					if err != nil || len(rows) != 1000 {
						b.Fatalf("incomplete decode rows=%d err=%v", len(rows), err)
					}
					cursorBenchmarkRows = rows
				}
			})
		}
	}
}
