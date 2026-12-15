// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"testing"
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
