package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

func TestFixtureArrowStoredValues(t *testing.T) {
	f := dataset(1000)
	payload, err := arrowPayload(f, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := ipc.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatal(reader.Err())
	}
	rec := reader.RecordBatch()
	if rec.NumCols() != 105 || rec.NumRows() != 2 {
		t.Fatalf("shape %dx%d", rec.NumRows(), rec.NumCols())
	}
	if got := rec.Column(0).(*array.Int64).Value(0); got != 1 {
		t.Fatal(got)
	}
	if got := rec.Column(1).(*array.Int32).Value(1); got != 2 {
		t.Fatal(got)
	}
	if got := rec.Column(49).(*array.String).Value(0); got != "value-00-0001" {
		t.Fatal(got)
	}
	if got := rec.Column(81).(*array.Int64).Value(0); got != 18263 {
		t.Fatal(got)
	}
	if got := rec.Column(93).(*array.Int64).Value(0); got != 1577836801000003 {
		t.Fatal(got)
	}
}
func TestDecodeCopyEpochAndSignedFields(t *testing.T) {
	f := fixture{Cols: []column{{"id", "i64"}, {"signed", "i32"}, {"day", "date"}, {"ts", "timestamp"}, {"s", "text"}}}
	var b bytes.Buffer
	b.WriteString("PGCOPY\n\xff\r\n\x00")
	for _, v := range []int32{0, 0} {
		binary.Write(&b, binary.BigEndian, v)
	}
	binary.Write(&b, binary.BigEndian, int16(5))
	for _, value := range []any{int64(1), int32(-7), int32(-10957), int64(-946684800000000)} {
		var cell bytes.Buffer
		binary.Write(&cell, binary.BigEndian, value)
		binary.Write(&b, binary.BigEndian, int32(cell.Len()))
		b.Write(cell.Bytes())
	}
	binary.Write(&b, binary.BigEndian, int32(3))
	b.WriteString("abc")
	binary.Write(&b, binary.BigEndian, int16(-1))
	rows, err := decodeCopy(f, b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1", "-7", "0", "0", "abc"}
	for i, v := range want {
		if rows[0][i] != v {
			t.Fatalf("field %d: %q", i, rows[0][i])
		}
	}
	if _, err := decodeCopy(f, append(b.Bytes(), 0)); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	if _, err := decodeCopy(f, b.Bytes()[:b.Len()-1]); err == nil {
		t.Fatal("truncated binary accepted")
	}
}

func TestMonitorShapeDoesNotExportPayloadOrKeys(t *testing.T) {
	line := `+1.000 [0 127.0.0.1:123] "ARROW.HSET.TYPED.IF" "continue" "guard" "expected" "\x00\xff\"\\" "registry" "row:1" "row:2"` + "\r\n"
	shape, _, err := monitorShape(line)
	if err != nil || shape.Command != "ARROW.HSET.TYPED.IF" || shape.Rows != 2 || shape.Bytes != 8+5+8+4+8+5+5 {
		t.Fatalf("shape=%+v err=%v", shape, err)
	}
	shape, _, err = monitorShape(`+1 [0 peer] "ARROW.HMGET.PRESENT" "fields" "row:1" "row:2"`)
	if err != nil || shape != (commandShape{"ARROW.HMGET.PRESENT", 2, 16}) {
		t.Fatalf("presence shape=%+v err=%v", shape, err)
	}
	if _, _, err := monitorShape(`+1 [0 peer] "ARROW.HSET" "truncated`); err == nil {
		t.Fatal("truncated monitor frame accepted")
	}
}
