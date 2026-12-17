// Reproducible Go client transport benchmark; endpoints must be exclusive fixtures.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const prefix = "copy-go:{bench}:"
const table = "copy_go_bench"
const index = "copy_go_bench_idx"
const clientRows = 4096
const clientBytes = 8 << 20

type column struct{ Name, Kind string }
type fixture struct {
	Cols     []column
	Rows     [][]any
	Schema   *arrow.Schema
	Packed   []byte
	Expected [][]string
}

func dataset(n int) fixture {
	f := fixture{}
	f.Cols = append(f.Cols, column{"id", "i64"})
	for _, spec := range []struct {
		prefix, kind string
		n            int
	}{{"i32_", "i32", 24}, {"i64_", "i64", 24}, {"text_", "text", 32}, {"date_", "date", 12}, {"timestamp_", "timestamp", 12}} {
		for j := 0; j < spec.n; j++ {
			f.Cols = append(f.Cols, column{spec.prefix + strconv.Itoa(j), spec.kind})
		}
	}
	fields := make([]arrow.Field, len(f.Cols))
	for i, c := range f.Cols {
		typ := arrow.DataType(arrow.PrimitiveTypes.Int64)
		if c.Kind == "i32" {
			typ = arrow.PrimitiveTypes.Int32
		}
		if c.Kind == "text" {
			typ = arrow.BinaryTypes.String
		}
		fields[i] = arrow.Field{Name: c.Name, Type: typ, Nullable: false}
		f.Packed = binary.BigEndian.AppendUint16(f.Packed, uint16(len(c.Name)))
		f.Packed = append(f.Packed, c.Name...)
	}
	f.Schema = arrow.NewSchema(fields, nil)
	for id := 1; id <= n; id++ {
		row := []any{int64(id)}
		for j := 0; j < 24; j++ {
			row = append(row, int32(id*(j+1)%1000000))
		}
		for j := 0; j < 24; j++ {
			row = append(row, int64(id)*int64(j+1)*100003)
		}
		for j := 0; j < 32; j++ {
			row = append(row, fmt.Sprintf("value-%02d-%04d", j, id%1000))
		}
		for j := 0; j < 12; j++ {
			row = append(row, pgtype.Date{Time: time.Unix(int64(18262+(id+j)%366)*86400, 0).UTC(), Valid: true})
		}
		for j := 0; j < 12; j++ {
			row = append(row, pgtype.Timestamp{Time: time.UnixMicro(1577836800000000 + int64(id)*1000003 + int64(j)).UTC(), Valid: true})
		}
		f.Rows = append(f.Rows, row)
		out := make([]string, len(row))
		for j, v := range row {
			out[j] = native(v)
		}
		f.Expected = append(f.Expected, out)
	}
	return f
}
func native(v any) string {
	switch x := v.(type) {
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case string:
		return x
	case pgtype.Date:
		return strconv.FormatInt(x.Time.Unix()/86400, 10)
	case pgtype.Timestamp:
		return strconv.FormatInt(x.Time.UnixMicro(), 10)
	default:
		panic(fmt.Sprintf("unsupported fixture value %T", v))
	}
}
func arrowPayload(f fixture, lo, hi int) ([]byte, error) {
	b := array.NewRecordBuilder(memory.DefaultAllocator, f.Schema)
	defer b.Release()
	for j, c := range f.Cols {
		for _, row := range f.Rows[lo:hi] {
			switch c.Kind {
			case "text":
				b.Field(j).(*array.StringBuilder).Append(row[j].(string))
			case "i32":
				b.Field(j).(*array.Int32Builder).Append(row[j].(int32))
			default:
				var v int64
				switch x := row[j].(type) {
				case int64:
					v = x
				case pgtype.Date:
					v = x.Time.Unix() / 86400
				case pgtype.Timestamp:
					v = x.Time.UnixMicro()
				}
				b.Field(j).(*array.Int64Builder).Append(v)
			}
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(f.Schema))
	if err := w.Write(rec); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if out.Len() > 512*1024 {
		return nil, fmt.Errorf("IPC request exceeds module limit: %d", out.Len())
	}
	return out.Bytes(), nil
}
func key(i int) string { return prefix + strconv.Itoa(i+1) }
func names(f fixture) []string {
	out := make([]string, len(f.Cols))
	for i, c := range f.Cols {
		out[i] = c.Name
	}
	return out
}
func digest(rows [][]string) string {
	h := sha256.New()
	for _, row := range rows {
		for _, v := range row {
			var size [8]byte
			binary.BigEndian.PutUint64(size[:], uint64(len(v)))
			h.Write(size[:])
			h.Write([]byte(v))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
func validate(f fixture, rows [][]string) error {
	if len(rows) != len(f.Rows) {
		return fmt.Errorf("rows: got %d want %d", len(rows), len(f.Rows))
	}
	for i, row := range rows {
		if len(row) != len(f.Cols) {
			return fmt.Errorf("row %d has %d fields", i, len(row))
		}
		for j, v := range row {
			if v != f.Expected[i][j] {
				return fmt.Errorf("row %d field %s: got %q want %q", i, f.Cols[j].Name, v, f.Expected[i][j])
			}
		}
	}
	return nil
}

type pgRunner struct{ c *pgx.Conn }

func (p pgRunner) reset(ctx context.Context, f fixture, indexed bool) error {
	if _, err := p.c.Exec(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
		return err
	}
	cols := make([]string, len(f.Cols))
	for i, c := range f.Cols {
		typ := map[string]string{"i32": "INTEGER", "i64": "BIGINT", "text": "TEXT", "date": "DATE", "timestamp": "TIMESTAMP"}[c.Kind]
		cols[i] = pgx.Identifier{c.Name}.Sanitize() + " " + typ
	}
	cols[0] += " PRIMARY KEY"
	if _, err := p.c.Exec(ctx, "CREATE TABLE "+table+" ("+strings.Join(cols, ",")+")"); err != nil {
		return err
	}
	if indexed {
		for _, c := range f.Cols[1:] {
			if _, err := p.c.Exec(ctx, "CREATE INDEX ON "+table+" ("+pgx.Identifier{c.Name}.Sanitize()+")"); err != nil {
				return err
			}
		}
	}
	var count int
	if err := p.c.QueryRow(ctx, "SELECT count(*) FROM pg_index WHERE indrelid='"+table+"'::regclass AND indisvalid AND indisready").Scan(&count); err != nil {
		return err
	}
	wanted := 1
	if indexed {
		wanted = len(f.Cols)
	}
	if count != wanted {
		return errors.New("PostgreSQL index coverage mismatch")
	}
	return nil
}
func (p pgRunner) load(ctx context.Context, f fixture) error {
	n, err := p.c.CopyFrom(ctx, pgx.Identifier{table}, names(f), pgx.CopyFromRows(f.Rows))
	if err != nil {
		return err
	}
	if n != int64(len(f.Rows)) {
		return fmt.Errorf("COPY count %d", n)
	}
	return nil
}

// COPY TO BINARY decoder for exactly this independently generated typed schema.
func decodeCopy(f fixture, data []byte) ([][]string, error) {
	r := bytes.NewReader(data)
	header := make([]byte, 11)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	if !bytes.Equal(header, []byte("PGCOPY\n\xff\r\n\x00")) {
		return nil, errors.New("bad COPY signature")
	}
	var flags, extra int32
	if err := binary.Read(r, binary.BigEndian, &flags); err != nil {
		return nil, err
	}
	if err := binary.Read(r, binary.BigEndian, &extra); err != nil {
		return nil, err
	}
	if flags != 0 || extra != 0 {
		return nil, errors.New("unexpected COPY header")
	}
	out := make([][]string, 0, len(f.Rows))
	for {
		var width int16
		if err := binary.Read(r, binary.BigEndian, &width); err != nil {
			return nil, err
		}
		if width == -1 {
			break
		}
		if int(width) != len(f.Cols) {
			return nil, errors.New("COPY width mismatch")
		}
		row := make([]string, len(f.Cols))
		for i, c := range f.Cols {
			var n int32
			if err := binary.Read(r, binary.BigEndian, &n); err != nil {
				return nil, err
			}
			if n < 0 || int64(n) > int64(r.Len()) {
				return nil, errors.New("invalid/null COPY cell")
			}
			value := make([]byte, n)
			if _, err := io.ReadFull(r, value); err != nil {
				return nil, err
			}
			switch c.Kind {
			case "text":
				row[i] = string(value)
			case "i32", "date":
				if n != 4 {
					return nil, errors.New("bad int32 COPY cell")
				}
				v := int64(int32(binary.BigEndian.Uint32(value)))
				if c.Kind == "date" {
					v += 10957
				}
				row[i] = strconv.FormatInt(v, 10)
			default:
				if n != 8 {
					return nil, errors.New("bad int64 COPY cell")
				}
				v := int64(binary.BigEndian.Uint64(value))
				if c.Kind == "timestamp" {
					v += 946684800000000
				}
				row[i] = strconv.FormatInt(v, 10)
			}
		}
		out = append(out, row)
	}
	if r.Len() != 0 {
		return nil, errors.New("COPY trailing bytes")
	}
	return out, nil
}
func (p pgRunner) read(ctx context.Context, f fixture) ([][]string, error) {
	var buffer bytes.Buffer
	_, err := p.c.PgConn().CopyTo(ctx, &buffer, "COPY (SELECT "+strings.Join(names(f), ",")+" FROM "+table+") TO STDOUT (FORMAT BINARY)")
	if err != nil {
		return nil, err
	}
	return decodeCopy(f, buffer.Bytes())
}
func trust(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(data) {
		return nil, errors.New("invalid CA")
	}
	return p, nil
}
func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "profile" {
		err = runProfile(os.Args[2:])
	} else {
		err = run()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
