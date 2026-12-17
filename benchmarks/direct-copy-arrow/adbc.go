package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	driver "github.com/adbc-drivers/redis/go"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/jackc/pgx/v5/pgtype"
)

type adbcRunner struct {
	db                  adbc.DatabaseWithContext
	conn                adbc.ConnectionWithContext
	st                  adbc.StatementWithContext
	mode, schema, index string
	f                   fixture
}

func driverOptions(mode string) map[string]string {
	schema := "public"
	live := "false"
	ownership := "managed"
	if mode == "adbc-live" {
		schema = "redis_live"
		live = "true"
		ownership = "live"
	}
	return map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URL"), driver.OptionStringBackend: "arrow", driver.OptionStringFlex: "false", driver.OptionStringDefaultSchema: schema, driver.OptionStringSchemaOwnership: ownership, driver.OptionStringLiveTables: live, driver.OptionStringArrowProfile: "fastest", driver.OptionStringArrowInsertBatchRows: "auto", driver.OptionStringTelemetryEnabled: "false", driver.OptionStringTelemetryInstallationID: "direct-copy-arrow-benchmark", driver.OptionStringTelemetryTrafficClass: "ci"}
}
func record(f fixture, lo, hi int, withKeys bool) arrow.RecordBatch {
	fields := make([]arrow.Field, 0, len(f.Cols)+1)
	if withKeys {
		fields = append(fields, arrow.Field{Name: "__key", Type: arrow.BinaryTypes.String})
	}
	for _, c := range f.Cols {
		kind := arrow.DataType(arrow.PrimitiveTypes.Int64)
		switch c.Kind {
		case "i32":
			kind = arrow.PrimitiveTypes.Int32
		case "text":
			kind = arrow.BinaryTypes.String
		case "date":
			kind = arrow.FixedWidthTypes.Date32
		case "timestamp":
			kind = &arrow.TimestampType{Unit: arrow.Microsecond}
		}
		fields = append(fields, arrow.Field{Name: c.Name, Type: kind})
	}
	b := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer b.Release()
	offset := 0
	if withKeys {
		offset = 1
	}
	for i := lo; i < hi; i++ {
		if withKeys {
			b.Field(0).(*array.StringBuilder).Append(key(i))
		}
		for j, c := range f.Cols {
			v := f.Rows[i][j]
			switch c.Kind {
			case "i32":
				b.Field(j + offset).(*array.Int32Builder).Append(v.(int32))
			case "i64":
				b.Field(j + offset).(*array.Int64Builder).Append(v.(int64))
			case "text":
				b.Field(j + offset).(*array.StringBuilder).Append(v.(string))
			case "date":
				b.Field(j + offset).(*array.Date32Builder).Append(arrow.Date32(v.(pgtype.Date).Time.Unix() / 86400))
			case "timestamp":
				b.Field(j + offset).(*array.TimestampBuilder).Append(arrow.Timestamp(v.(pgtype.Timestamp).Time.UnixMicro()))
			}
		}
	}
	return b.NewRecordBatch()
}
func (a *adbcRunner) close(ctx context.Context) {
	if a.st != nil {
		a.st.Close(ctx)
	}
	if a.conn != nil {
		a.conn.Close(ctx)
	}
	if a.db != nil {
		a.db.Close(ctx)
	}
}
func (a *adbcRunner) setup(ctx context.Context, r *redisRunner, f fixture, mode string, indexed bool) error {
	a.f, a.mode = f, mode
	opts := driverOptions(mode)
	a.schema = opts[driver.OptionStringDefaultSchema]
	var err error
	a.db, err = driver.NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, opts)
	if err != nil {
		return err
	}
	a.conn, err = a.db.Open(ctx)
	if err != nil {
		return err
	}
	a.st, err = a.conn.NewStatement(ctx)
	if err != nil {
		return err
	}
	if mode == "adbc-managed" {
		for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: table, adbc.OptionValueIngestTargetDBSchema: a.schema, adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeCreate} {
			if err = a.st.SetOption(ctx, k, v); err != nil {
				return err
			}
		}
		indexes := "*"
		if !indexed {
			indexes = " , "
		}
		if err = a.st.SetOption(ctx, driver.OptionStringIngestIndexColumns, indexes); err != nil {
			return err
		}
		empty := record(f, 0, 0, false)
		defer empty.Release()
		if err = a.st.Bind(ctx, empty); err != nil {
			return err
		}
		n, e := a.st.ExecuteUpdate(ctx)
		if e != nil {
			return e
		}
		if n != 0 {
			return fmt.Errorf("empty create wrote %d rows", n)
		}
	} else {
		values := []any{}
		types := map[string]string{}
		encodings := map[string]string{}
		for j, c := range f.Cols {
			values = append(values, c.Name, native(f.Rows[0][j]))
			types[c.Name] = map[string]string{"i32": "INTEGER", "i64": "BIGINT", "text": "TEXT", "date": "DATE", "timestamp": "TIMESTAMP"}[c.Kind]
			encodings[c.Name] = "native"
		}
		seed := prefix + "seed"
		if err = r.c.HSet(ctx, seed, values...).Err(); err != nil {
			return err
		}
		o := driver.HashAdoptOptions{Prefix: prefix, Schema: a.schema, Table: table, Types: types, Encodings: encodings, Apply: true}
		if !indexed {
			o.IndexColumns = []string{}
		}
		if mode == "adbc-live" {
			registration, e := driver.RegisterLiveHashes(ctx, opts, o)
			if e != nil {
				return e
			}
			a.index = registration.Index
		} else {
			args := []any{"FT.CREATE", index, "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA"}
			for _, c := range f.Cols {
				kind := "NUMERIC"
				if c.Kind == "text" {
					kind = "TAG"
				}
				args = append(args, c.Name, kind)
				if !indexed {
					args = append(args, "NOINDEX")
				}
			}
			if err = r.c.Do(ctx, args...).Err(); err != nil {
				return err
			}
			o.Mode = "unmanaged"
			o.IndexColumns = nil
			o.Index = index
			registration, e := driver.AdoptHashes(ctx, opts, o)
			if e != nil {
				return e
			}
			a.index = registration.Index
		}
		if err = r.c.Del(ctx, seed).Err(); err != nil {
			return err
		}
		if err = r.ready(ctx, a.index, 0); err != nil {
			return err
		}
		if err = r.checkIndex(ctx, a.index, f, indexed); err != nil {
			return err
		}
	}
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: table, adbc.OptionValueIngestTargetDBSchema: a.schema, adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeAppend} {
		if err = a.st.SetOption(ctx, k, v); err != nil {
			return err
		}
	}
	return nil
}
func (a *adbcRunner) load(ctx context.Context) error {
	rec := record(a.f, 0, len(a.f.Rows), a.mode != "adbc-managed")
	defer rec.Release()
	if err := a.st.Bind(ctx, rec); err != nil {
		return err
	}
	n, err := a.st.ExecuteUpdate(ctx)
	if err != nil {
		return err
	}
	if n != int64(len(a.f.Rows)) {
		return fmt.Errorf("ADBC receipt %d", n)
	}
	return nil
}
func (a *adbcRunner) ready(ctx context.Context) error {
	st, err := a.conn.NewStatement(ctx)
	if err != nil {
		return err
	}
	defer st.Close(ctx)
	if err = st.SetSqlQuery(ctx, "SELECT COUNT(*) FROM "+a.schema+"."+table); err != nil {
		return err
	}
	reader, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		return err
	}
	defer reader.Release()
	if !reader.Next() {
		return fmt.Errorf("count returned no batch: %v", reader.Err())
	}
	v := reader.RecordBatch().Column(0).(*array.Int64).Value(0)
	if v != int64(len(a.f.Rows)) {
		return fmt.Errorf("readiness count %d", v)
	}
	for reader.Next() {
	}
	return reader.Err()
}
func (a *adbcRunner) read(ctx context.Context) ([][]string, error) {
	st, err := a.conn.NewStatement(ctx)
	if err != nil {
		return nil, err
	}
	defer st.Close(ctx)
	if err = st.SetSqlQuery(ctx, "SELECT "+strings.Join(names(a.f), ",")+" FROM "+a.schema+"."+table); err != nil {
		return nil, err
	}
	reader, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		return nil, err
	}
	defer reader.Release()
	out := make([][]string, 0, len(a.f.Rows))
	for reader.Next() {
		rec := reader.RecordBatch()
		if rec.NumCols() != 105 {
			return nil, fmt.Errorf("ADBC read width %d", rec.NumCols())
		}
		for row := 0; row < int(rec.NumRows()); row++ {
			values := make([]string, 105)
			for col := range values {
				if rec.Column(col).IsNull(row) {
					return nil, fmt.Errorf("unexpected SQL NULL")
				}
				switch v := rec.Column(col).(type) {
				case *array.Int64:
					values[col] = strconv.FormatInt(v.Value(row), 10)
				case *array.Int32:
					values[col] = strconv.FormatInt(int64(v.Value(row)), 10)
				case *array.String:
					values[col] = v.Value(row)
				case *array.Date32:
					values[col] = strconv.FormatInt(int64(v.Value(row)), 10)
				case *array.Timestamp:
					t := rec.Schema().Field(col).Type.(*arrow.TimestampType)
					if t.Unit != arrow.Microsecond {
						return nil, fmt.Errorf("unexpected timestamp unit %v", t.Unit)
					}
					values[col] = strconv.FormatInt(int64(v.Value(row)), 10)
				default:
					return nil, fmt.Errorf("unexpected Arrow type %T", v)
				}
			}
			out = append(out, values)
		}
	}
	return out, reader.Err()
}
