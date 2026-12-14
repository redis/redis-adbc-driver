// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type managedStreamingCase struct {
	name          string
	rows, columns int
	valueBytes    int
	pages         int
}

var managedStreamingCases = []managedStreamingCase{
	{"narrow-page", 10000, 3, 20, 1},
	{"wide-values-page", 10000, 3, 128, 1},
	{"wide-columns-page", 10000, 16, 20, 1},
	{"oversized-frame", 10000, 16, 128, 1},
	{"oversized-bulk", 1, 1, 20 << 20, 1},
	{"four-cursor-pages", 10000, 16, 20, 4},
}

func (c managedStreamingCase) frame(seed byte) ([]byte, string) {
	// Exercise exact binary values, including real NUL and CR/LF bytes.
	value := strings.Repeat(string([]byte{seed, 0, '\r', '\n'}), (c.valueBytes+3)/4)[:c.valueBytes]
	var body strings.Builder
	body.WriteString("*2\r\n%2\r\n" + keyBlob("warning") + "*0\r\n" + keyBlob("results") + fmt.Sprintf("*%d\r\n", c.rows))
	for range c.rows {
		body.WriteString("%1\r\n" + keyBlob("extra_attributes") + fmt.Sprintf("%%%d\r\n", c.columns))
		for column := range c.columns {
			body.WriteString(keyBlob(fmt.Sprintf("c%d", column)) + keyBlob(value))
		}
	}
	body.WriteString(":42\r\n")
	return []byte(body.String()), value
}

func (c managedStreamingCase) keys() []string {
	keys := make([]string, c.columns)
	for i := range keys {
		keys[i] = fmt.Sprintf("c%d", i)
	}
	return keys
}

func managedStreamingRowsMatch(rows []aggRow, count int, keys []string, value string) bool {
	if len(rows) != count {
		return false
	}
	for _, row := range rows {
		if len(row) != len(keys) {
			return false
		}
		for _, key := range keys {
			if got, ok := row[key]; !ok || got != value {
				return false
			}
		}
	}
	return true
}

func managedStreamingRead(ctx context.Context, cursor *aggCursor, mode string) ([]aggRow, error) {
	var raw []byte
	var err error
	if mode == "raw" {
		raw, err = cursor.node.raw(ctx, "FT.CURSOR", "READ", "idx", 42)
	} else {
		raw, err = cursor.readRawFrame(ctx, "FT.CURSOR", "READ", "idx", 42)
	}
	if err != nil {
		return nil, err
	}
	rows, id, warning, err := parseManagedRawCursor(raw, nil)
	if err == nil && (id != 42 || warning) {
		err = fmt.Errorf("unexpected cursor or warning: %d %t", id, warning)
	}
	return rows, err
}

// BenchmarkManagedStreamingPages consumes complete replies from an actual TCP
// peer through the public command API. It includes final owned row decoding.
// It includes full row/key/value validation in the measured interval and is
// not a Redis or native C Arrow query timing.
func BenchmarkManagedStreamingPages(b *testing.B) {
	for _, fixture := range managedStreamingCases {
		frame, want := fixture.frame('a')
		keys := fixture.keys()
		for _, mode := range []string{"raw", "stream-retain16MiB"} {
			b.Run(fixture.name+"/"+mode, func(b *testing.B) {
				client := managedReplyBenchmarkClient(b, frame)
				cursor := &aggCursor{node: searchConn{client}}
				ctx := context.Background()
				var peakCapacity, retainedCapacity int
				b.ReportAllocs()
				b.SetBytes(int64(len(frame) * fixture.pages))
				b.ResetTimer()
				for b.Loop() {
					for range fixture.pages {
						rows, err := managedStreamingRead(ctx, cursor, mode)
						if err != nil || !managedStreamingRowsMatch(rows, fixture.rows, keys, want) {
							b.Fatalf("incomplete or inexact decode: rows=%d err=%v", len(rows), err)
						}
						if cursor.rawFrame != nil {
							peakCapacity = max(peakCapacity, cursor.rawFrame.Cap())
						}
						cursor.releaseRawFrame()
						retainedCapacity = 0
						if cursor.rawFrame != nil {
							retainedCapacity = cursor.rawFrame.Cap()
						}
						cursorBenchmarkRows = rows
					}
				}
				b.ReportMetric(float64(len(frame)), "frame-B")
				b.ReportMetric(float64(fixture.pages), "pages/op")
				b.ReportMetric(float64(peakCapacity), "peak-buffer-cap-B")
				b.ReportMetric(float64(retainedCapacity), "retained-buffer-cap-B")
			})
		}
	}
}

func TestManagedRawTCPFrameReuseOwnsRows(t *testing.T) {
	fixture := managedStreamingCase{"ownership", 2, 2, 20, 2}
	first, wantFirst := fixture.frame('a')
	second, wantSecond := fixture.frame('b')
	client := managedReplyFramesClient(t, [][]byte{first, second})
	cursor := &aggCursor{node: searchConn{client}}
	rows, err := managedStreamingRead(context.Background(), cursor, "stream-retain16MiB")
	if err != nil || len(rows) != fixture.rows {
		t.Fatal(err, len(rows))
	}
	frame := cursor.rawFrame
	cursor.releaseRawFrame()
	next, err := managedStreamingRead(context.Background(), cursor, "stream-retain16MiB")
	if err != nil || len(next) != fixture.rows || next[0]["c0"] != wantSecond || rows[0]["c0"] != wantFirst || cursor.rawFrame != frame {
		t.Fatal("lost prior row ownership or frame reuse", err)
	}
	clear(cursor.rawFrame.Bytes())
	if rows[0]["c0"] != wantFirst || next[0]["c0"] != wantSecond {
		t.Fatal("decoded rows borrowed frame bytes")
	}
}

func TestManagedStreamingRowsValidation(t *testing.T) {
	fixture := managedStreamingCase{"validation", 3, 2, 20, 1}
	frame, want := fixture.frame('a')
	rows, _, _, err := parseManagedRawCursor(frame, nil)
	if err != nil || !managedStreamingRowsMatch(rows, fixture.rows, fixture.keys(), want) {
		t.Fatal("valid exact binary rows rejected", err)
	}
	// The original edge/count-only check missed a middle row's non-first field.
	rows[1]["c1"] = "different"
	if managedStreamingRowsMatch(rows, fixture.rows, fixture.keys(), want) {
		t.Fatal("accepted wrong middle-row column")
	}
	rows[1]["c1"] = want
	rows[1]["other"] = rows[1]["c1"]
	delete(rows[1], "c1")
	if managedStreamingRowsMatch(rows, fixture.rows, fixture.keys(), want) {
		t.Fatal("accepted wrong column name")
	}
}
