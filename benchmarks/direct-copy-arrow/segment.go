package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/jackc/pgx/v5/pgtype"
)

const segmentIPCMax = 8 << 20

type segmentPage struct {
	key  string
	rows int
}

type segmentRunner struct {
	redis      *redisRunner
	pages      []segmentPage
	loadShapes []commandShape
	readShapes []commandShape
	replyBytes int
}

type segmentPlan struct {
	Fields []string `json:"fields"`
	Offset int      `json:"offset"`
	Rows   int      `json:"rows"`
}

func segmentColumnType(kind string) arrow.DataType {
	switch kind {
	case "text":
		return &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int32, ValueType: arrow.BinaryTypes.String}
	case "timestamp":
		return &arrow.TimestampType{Unit: arrow.Microsecond}
	default:
		return arrow.PrimitiveTypes.Int64
	}
}

func segmentPayload(f fixture, lo, hi int) ([]byte, error) {
	fields := make([]arrow.Field, len(f.Cols))
	for i, c := range f.Cols {
		fields[i] = arrow.Field{Name: c.Name, Type: segmentColumnType(c.Kind)}
	}
	schema := arrow.NewSchema(fields, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	builder.Reserve(hi - lo)
	for i, col := range f.Cols {
		switch col.Kind {
		case "text":
			b := builder.Field(i).(*array.BinaryDictionaryBuilder)
			for _, row := range f.Rows[lo:hi] {
				if err := b.AppendString(row[i].(string)); err != nil {
					return nil, err
				}
			}
		case "timestamp":
			b := builder.Field(i).(*array.TimestampBuilder)
			for _, row := range f.Rows[lo:hi] {
				b.Append(arrow.Timestamp(row[i].(pgtype.Timestamp).Time.UnixMicro()))
			}
		default:
			b := builder.Field(i).(*array.Int64Builder)
			for _, row := range f.Rows[lo:hi] {
				switch v := row[i].(type) {
				case int64:
					b.Append(v)
				case int32:
					b.Append(int64(v))
				case pgtype.Date:
					b.Append(v.Time.Unix() / 86400)
				default:
					return nil, fmt.Errorf("unsupported segment fixture column %q", col.Name)
				}
			}
		}
	}
	rec := builder.NewRecordBatch()
	defer rec.Release()
	var buf bytes.Buffer
	writer := ipc.NewWriter(&buf, ipc.WithSchema(schema))
	if err := writer.Write(rec); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// The fixture keeps page keys in one shard. Each operation discovers the
// effective limits for that shard before sending writes or projections.
func (s *segmentRunner) load(ctx context.Context, f fixture) error {
	l, err := s.redis.discover(ctx)
	if err != nil {
		return err
	}
	if l.SegmentRows < 1 || l.SegmentOutputRows < 1 || l.ReplyBytes < 1024 {
		return fmt.Errorf("invalid segment limits")
	}
	s.pages = nil
	s.loadShapes = nil
	for lo := 0; lo < len(f.Rows); {
		pageKey := prefix + "segment:" + strconv.Itoa(len(s.pages))
		// Input IPC is capped structurally. Also keep headroom for metadata
		// differences when the server re-encodes the full-width projection.
		byteCap := min(segmentIPCMax, l.Bytes-len(pageKey), l.ReplyBytes*7/8)
		count := min(l.SegmentRows, len(f.Rows)-lo)
		var buf []byte
		for {
			buf, err = segmentPayload(f, lo, lo+count)
			if err != nil {
				return err
			}
			if len(buf) <= byteCap {
				break
			}
			if count == 1 {
				return fmt.Errorf("one segment row exceeds the %d-byte client IPC budget", byteCap)
			}
			count /= 2
		}
		n, err := s.redis.c.Do(ctx, "ARROW.SEGMENT.SET.V3", pageKey, buf).Int()
		if err != nil {
			return err
		}
		if n != count {
			return fmt.Errorf("segment acknowledgment %d, expected %d", n, count)
		}
		s.pages = append(s.pages, segmentPage{pageKey, count})
		s.loadShapes = append(s.loadShapes, commandShape{"ARROW.SEGMENT.SET.V3", count, len(pageKey) + len(buf)})
		lo += count
	}
	return nil
}

func segmentDecode(f fixture, n int, buf []byte) ([][]string, error) {
	reader, err := ipc.NewReader(bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	defer reader.Release()
	if !reader.Next() {
		if err := reader.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("segment projection missing batch")
	}
	rec := reader.RecordBatch()
	if rec.NumRows() != int64(n) || rec.NumCols() != int64(len(f.Cols)) {
		return nil, fmt.Errorf("unexpected segment projection shape %dx%d", rec.NumRows(), rec.NumCols())
	}
	rows := make([][]string, n)
	cells := make([]string, n*len(f.Cols))
	for i := range rows {
		rows[i] = cells[i*len(f.Cols) : (i+1)*len(f.Cols)]
	}
	for j, c := range f.Cols {
		col := rec.Column(j)
		if rec.Schema().Field(j).Name != c.Name || !arrow.TypeEqual(col.DataType(), segmentColumnType(c.Kind)) || col.NullN() != 0 {
			return nil, fmt.Errorf("unexpected name, type or null in segment projection column %d", j)
		}
		switch a := col.(type) {
		case *array.Int64:
			for i := range rows {
				rows[i][j] = strconv.FormatInt(a.Value(i), 10)
			}
		case *array.Timestamp:
			for i := range rows {
				rows[i][j] = strconv.FormatInt(int64(a.Value(i)), 10)
			}
		case *array.Dictionary:
			values := a.Dictionary().(*array.String)
			for i := range rows {
				idx := a.GetValueIndex(i)
				if idx < 0 || idx >= values.Len() || values.IsNull(idx) {
					return nil, fmt.Errorf("invalid segment dictionary index in column %d row %d", j, i)
				}
				rows[i][j] = values.Value(idx)
			}
		default:
			return nil, fmt.Errorf("unsupported segment projection array %T", a)
		}
	}
	if reader.Next() {
		return nil, fmt.Errorf("unexpected extra segment projection batch")
	}
	return rows, reader.Err()
}

func (s *segmentRunner) read(ctx context.Context, f fixture) ([][]string, error) {
	l, err := s.redis.discover(ctx)
	if err != nil {
		return nil, err
	}
	if l.SegmentOutputRows < 1 || l.ReplyBytes < 1024 {
		return nil, fmt.Errorf("invalid segment projection limits")
	}
	fields := names(f)
	all := make([][]string, 0, len(f.Rows))
	s.readShapes = nil
	s.replyBytes = 0
	for _, page := range s.pages {
		for offset := 0; offset < page.rows; {
			count := min(l.SegmentOutputRows, page.rows-offset)
			plan, err := json.Marshal(segmentPlan{Fields: fields, Offset: offset, Rows: count})
			if err != nil {
				return nil, err
			}
			data, err := s.redis.c.Do(ctx, "ARROW.SEGMENT.PROJECT", page.key, plan).Text()
			if err != nil {
				return nil, err
			}
			s.replyBytes += len(data)
			if len(data) > l.ReplyBytes {
				return nil, fmt.Errorf("segment reply exceeded discovered budget")
			}
			rows, err := segmentDecode(f, count, []byte(data))
			if err != nil {
				return nil, err
			}
			all = append(all, rows...)
			s.readShapes = append(s.readShapes, commandShape{"ARROW.SEGMENT.PROJECT", count, len(page.key) + len(plan)})
			offset += count
		}
	}
	return all, nil
}
