// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
//go:build cgo

package redis

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unsafe"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/cdata"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Canaries for #647. Each confirms that the pinned Arrow Go still has the
// defect a driver workaround covers. When a bump fixes one, its canary fails
// and names the workaround to remove in the same change; the outcome tests
// (TestCImportedNullRoundTripValidation, TestRetainedPartitionIPCNestedNull,
// the Map/sliced STRUCT Python and lifetime probes) must keep passing.
func TestArrowGoWorkaroundCanaries(t *testing.T) {
	t.Run("cdata_null_buffers", func(t *testing.T) {
		src := array.NewNull(3)
		defer src.Release()
		imported := cDataRoundTrip(t, src)
		defer imported.Release()
		expectNullBufferDefect(t, imported, "remove the NULL placeholder from validateInputArray/validationData (arrow_validate.go). A NULL built with zero buffers through the Go API (TestCImportedNullValidation) still fails ValidateFull there: keep accepting it for Go callers, or change that test deliberately")
	})
	t.Run("ipc_null_buffers", func(t *testing.T) {
		col := array.NewNull(2)
		defer col.Release()
		schema := arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.Null, Nullable: true}}, nil)
		rec := array.NewRecordBatch(schema, []arrow.Array{col}, 2)
		defer rec.Release()
		r, err := ipc.NewReader(bytes.NewReader(retainedTestEncode(t, rec)))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Release()
		if !r.Next() {
			t.Fatal(r.Err())
		}
		expectNullBufferDefect(t, r.RecordBatch().Column(0), "remove retainedCanonicalNullBuffers (partition_retained_ipc.go)")
	})
	t.Run("cdata_map_null_key", func(t *testing.T) {
		keys := inventoryJSON(t, memory.DefaultAllocator, arrow.BinaryTypes.String, `["k"]`)
		defer keys.Release()
		items := inventoryJSON(t, memory.DefaultAllocator, arrow.PrimitiveTypes.Int64, `[1]`)
		defer items.Release()
		offsets := inventoryJSON(t, memory.DefaultAllocator, arrow.PrimitiveTypes.Int32, `[0,1]`)
		defer offsets.Release()
		dt := arrow.MapOf(arrow.BinaryTypes.String, arrow.PrimitiveTypes.Int64)
		entries := array.NewData(dt.Elem(), 1, []*memory.Buffer{nil}, []arrow.ArrayData{keys.Data(), items.Data()}, 0, 0)
		defer entries.Release()
		data := array.NewData(dt, 1, []*memory.Buffer{nil, offsets.Data().Buffers()[1]}, []arrow.ArrayData{entries}, 0, 0)
		defer data.Release()
		m := array.NewMapData(data)
		defer m.Release()
		// The Go exporter validates Maps, so corrupt the exported key header
		// as a foreign producer could (see test_map_null_key_c_import_*).
		err := importCorrupted(t, m, func(a *cArrayHeader) { a.child(0).child(0).nullCount = 1 })
		t.Logf("NULL Map key import: %v", err)
		if err == nil || !strings.HasPrefix(err.Error(), "panic:") {
			t.Fatalf("apache/arrow-go#1570 is in this Arrow Go version (import returned %v instead of panicking): remove the Map NULL entries/keys check from array_check in pkg/input_preflight.c. Bind then reports Arrow's error through errToAdbcErr (StatusUnknown, not InvalidArgument), so keep the status and message contract when removing it (#647).", err)
		}
	})
	t.Run("cdata_sliced_struct", func(t *testing.T) {
		values := inventoryJSON(t, memory.DefaultAllocator, arrow.PrimitiveTypes.Int64, `[101,202,303,404]`)
		defer values.Release()
		parent, err := array.NewStructArray([]arrow.Array{values}, []string{"x"})
		if err != nil {
			t.Fatal(err)
		}
		defer parent.Release()
		src := array.NewSlice(parent, 1, 3)
		defer src.Release()
		imported := cDataRoundTrip(t, src)
		defer imported.Release()
		if array.Equal(src, imported) {
			t.Fatal("apache/arrow-go#1600 is in this Arrow Go version: re-qualify #460 (sliced STRUCT C Data round trip, benchmarks/ffi-release-gc/lifetime.py) and close it if it passes (#647)")
		}
	})
	t.Run("cdata_sparse_union_short_child", func(t *testing.T) {
		codes := inventoryJSON(t, memory.DefaultAllocator, arrow.PrimitiveTypes.Int8, `[0,0,0]`)
		defer codes.Release()
		child := inventoryJSON(t, memory.DefaultAllocator, arrow.PrimitiveTypes.Int64, `[1,2,3]`)
		defer child.Release()
		u, err := array.NewSparseUnionFromArraysWithFields(codes, []arrow.Array{child}, []string{"c"})
		if err != nil {
			t.Fatal(err)
		}
		defer u.Release()
		err = importCorrupted(t, u, func(a *cArrayHeader) { a.child(0).length = 1 })
		t.Logf("short sparse union child import: %v", err)
		if err == nil || !strings.HasPrefix(err.Error(), "panic:") {
			t.Fatalf("Arrow Go's importer no longer panics on a short sparse union child (got %v). apache/arrow-go#1696 returns arrow.ErrInvalid for short sparse children and duplicate type codes: if this is that error, those two checks in pkg/input_preflight.c may be removable once a test shows duplicate codes are rejected too; keep the other union schema checks until each is shown redundant. If the import was accepted, keep the check (#647)", err)
		}
	})
}

func expectNullBufferDefect(t *testing.T, a arrow.Array, fix string) {
	t.Helper()
	if len(a.Data().Buffers()) != 0 {
		t.Fatalf("apache/arrow-go#1550 is in this Arrow Go version (decoded NULL has %d buffers): %s (#647)", len(a.Data().Buffers()), fix)
	}
	err := array.ValidateFull(a)
	if err == nil {
		t.Fatalf("apache/arrow-go#1550 is in this Arrow Go version (bufferless NULL validates): %s (#647)", fix)
	}
	if !strings.Contains(err.Error(), "expected at least 1 buffers for null, got 0") {
		t.Fatalf("unexpected NULL validation error: %v", err)
	}
	// The driver's adaptation still accepts the same array.
	if err := validateInputArray(a); err != nil {
		t.Fatal(err)
	}
}

// cArrayHeader mirrors the C Data ArrowArray ABI, so tests can make the
// malformed headers that a foreign producer could send.
type cArrayHeader struct {
	length, nullCount, offset, nBuffers, nChildren int64
	buffers                                        unsafe.Pointer
	children                                       **cArrayHeader
	dictionary                                     *cArrayHeader
	release, privateData                           unsafe.Pointer
}

func (a *cArrayHeader) child(i int) *cArrayHeader {
	return unsafe.Slice(a.children, a.nChildren)[i]
}

// importCorrupted exports a, corrupts the exported header and imports it,
// reporting an importer panic as an error that starts with "panic:".
func importCorrupted(t *testing.T, a arrow.Array, corrupt func(*cArrayHeader)) (err error) {
	t.Helper()
	if unsafe.Sizeof(cdata.CArrowArray{}) != unsafe.Sizeof(cArrayHeader{}) {
		t.Fatal("ArrowArray header mirror does not match the C ABI")
	}
	var carr cdata.CArrowArray
	var csch cdata.CArrowSchema
	cdata.ExportArrowArray(a, &carr, &csch)
	corrupt((*cArrayHeader)(unsafe.Pointer(&carr)))
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
		// An importer that panicked before moving the array leaves it here.
		if (*cArrayHeader)(unsafe.Pointer(&carr)).release != nil {
			cdata.ReleaseCArrowArray(&carr)
		}
	}()
	_, imported, err := cdata.ImportCArray(&carr, &csch)
	if err == nil {
		imported.Release()
	}
	return err
}
