// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"io"
	"net"
	"testing"
	"time"
)

func typedHashPayload(t *testing.T, both bool) []byte {
	t.Helper()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "__key", Type: arrow.BinaryTypes.Binary},
		{Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "1.int64", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for i, key := range []string{"a", "b", "c", "d"} {
		b.Field(0).(*array.BinaryBuilder).Append([]byte(key))
		b.Field(1).(*array.BinaryBuilder).Append([]byte("1"))
		raw := b.Field(2).(*array.BinaryBuilder)
		n := b.Field(3).(*array.Int64Builder)
		switch i {
		case 0:
			if both {
				raw.Append([]byte("1"))
			} else {
				raw.AppendNull()
			}
			n.Append(9007199254740993)
		case 1:
			raw.Append([]byte("1.0"))
			n.AppendNull()
		case 2:
			raw.AppendNull()
			n.AppendNull()
		case 3:
			raw.Append([]byte{'a', 0, 'b'})
			n.AppendNull()
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestTypedHashIPCValidation(t *testing.T) {
	keys := []string{"a", "b", "c", "d"}
	pos := []int{0, 1, 2, 3}
	data := typedHashPayload(t, false)
	rec, err := readArrowHashSelectionTypes(bytes.NewReader(data), keys, pos, 2, nil, []byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Release()
	if got := rec.Column(3).(*array.Int64).Value(0); got != 9007199254740993 {
		t.Fatal(got)
	}
	if got := rec.Column(2).(*array.Binary).Value(3); !bytes.Equal(got, []byte{'a', 0, 'b'}) {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name  string
		data  []byte
		kinds []byte
		keys  []string
	}{
		{"both representations", typedHashPayload(t, true), []byte{0, 1}, keys},
		{"missing typed witness", data, nil, keys},
		{"wrong kind", data, []byte{0, 0}, keys},
		{"invalid kind", data, []byte{0, 2}, keys},
		{"typed identity", data, []byte{1, 1}, keys},
		{"wrong order", data, []byte{0, 1}, []string{"b", "a", "c", "d"}},
		{"truncated", data[:len(data)-1], []byte{0, 1}, keys},
		{"trailing frame", append(append([]byte(nil), data...), data...), []byte{0, 1}, keys},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := readArrowHashSelectionTypes(bytes.NewReader(tc.data), tc.keys, pos, 2, nil, tc.kinds)
			if r != nil {
				r.Release()
			}
			if err == nil {
				t.Fatal("accepted invalid typed IPC")
			}
		})
	}
}

func TestTypedHashFallbackRequiresCompleteNativeRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, reply  string
		wantFallback bool
	}{
		{"complete refusal", "-NOPERM typed denied\r\n-NOPERM typed denied\r\n", true},
		{"transport loss after refusal", "-NOPERM typed denied\r\n$100\r\nx", false},
		{"invalid IPC after refusal", "-NOPERM typed denied\r\n$3\r\nbad\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ctx = context.WithValue(ctx, arrowHashKindsKey{}, []byte{0, 1})
			client, server := net.Pipe()
			defer client.Close()
			wire := &arrowSearchWire{Conn: client, reader: bufio.NewReader(client), writer: bufio.NewWriter(client)}
			wire.watch(ctx)
			conn := &connectionImpl{store: &store{}}
			defer conn.arrowSearchPool.close()
			if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
				t.Fatal(err)
			}
			conn.arrowSearchPool.release(wire, true)
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				r := bufio.NewReader(server)
				for range 2 {
					args, err := readRESPArray(r)
					if err != nil {
						done <- err
						return
					}
					if args[0] != "ARROW.HMGET.TYPED" {
						done <- fmt.Errorf("wrong command %v", args)
						return
					}
				}
				_, err := io.WriteString(server, tc.reply)
				done <- err
			}()
			packed, err := packArrowHashFields([]string{rowIDField, "f"})
			if err != nil {
				t.Fatal(err)
			}
			keys := []string{"a", "b"}
			requests := []arrowHashRequest{projectedArrowHashRequest(packed, keys, []int{0}), projectedArrowHashRequest(packed, keys, []int{1})}
			err = conn.consumeArrowHashRequests(ctx, packed, keys, []string{"a", "b"}, requests, func(arrow.RecordBatch, []int) error { t.Fatal("consumed an invalid page"); return nil })
			if (err == errArrowTypedHashUnavailable) != tc.wantFallback || err == nil {
				t.Fatalf("got %v fallback=%t", err, tc.wantFallback)
			}
			_ = client.Close()
			if err := <-done; err != nil && tc.wantFallback {
				t.Fatal(err)
			}
		})
	}
}

func TestTypedHashCompactNullFallback(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{{Name: "__key", Type: arrow.BinaryTypes.Binary}, {Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true}, {Name: "1", Type: arrow.Null, Nullable: true}, {Name: "1.int64", Type: arrow.PrimitiveTypes.Int64, Nullable: true}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.BinaryBuilder).Append([]byte("a"))
	b.Field(1).(*array.BinaryBuilder).Append([]byte("1"))
	b.Field(2).AppendNull()
	b.Field(3).(*array.Int64Builder).Append(9007199254740993)
	rec := b.NewRecordBatch()
	defer rec.Release()
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parsed, err := readArrowHashSelectionTypes(bytes.NewReader(out.Bytes()), []string{"a"}, []int{0}, 2, nil, []byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	defer parsed.Release()
	p := &scanProjection{hashFields: []string{"v"}, hashPositions: []int{1}, columns: []projectionColumn{{column: columnMeta{Name: "v", Type: typeInt64}, decodeBinary: bindStoredBinaryDecode(columnMeta{Type: typeInt64}), outputs: []int{0}}}}
	row := make([]Value, 1)
	input := hashProjectionRow{columns: []*array.Binary{parsed.Column(1).(*array.Binary), nil}, numbers: []*array.Int64{nil, parsed.Column(3).(*array.Int64)}}
	if err := p.decodeHashProjection(input, row); err != nil {
		t.Fatal(err)
	}
	if row[0].Null || row[0].I != 9007199254740993 {
		t.Fatal(row[0])
	}
}
