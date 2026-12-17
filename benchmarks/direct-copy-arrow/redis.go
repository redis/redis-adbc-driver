package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/jackc/pgx/v5/pgtype"
	redis "github.com/redis/go-redis/v9"
)

type commandShape struct {
	Command string `json:"command"`
	Rows    int    `json:"rows"`
	Bytes   int    `json:"argument_bytes"`
}
type limits struct {
	Version           int `json:"version"`
	HashRows          int `json:"hash-insert-max-rows"`
	IPCRows           int `json:"ipc-insert-max-rows"`
	ReadRows          int `json:"hash-batch-max-rows"`
	Values            int `json:"bulk-max-array-values"`
	Bytes             int `json:"bulk-request-max-bytes"`
	ReplyBytes        int `json:"bulk-reply-max-bytes"`
	SegmentRows       int `json:"segment-insert-max-rows"`
	SegmentOutputRows int `json:"segment-output-max-rows"`
}
type redisRunner struct {
	c      *redis.Client
	shapes []commandShape
}

func (r *redisRunner) discover(ctx context.Context) (limits, error) {
	var l limits
	b, err := r.c.Do(ctx, "ARROW.LIMITS", prefix+"limits").Text()
	if err != nil {
		return l, err
	}
	if err = json.Unmarshal([]byte(b), &l); err != nil {
		return l, err
	}
	if l.Version != 1 || l.HashRows < 1 || l.ReadRows < 1 || l.IPCRows < 1 || l.Values < 1 || l.Bytes < 1024 {
		return l, errors.New("invalid dynamic limits")
	}
	return l, nil
}
func (r *redisRunner) clear(ctx context.Context) error {
	indexes, err := r.c.Do(ctx, "FT._LIST").StringSlice()
	if err != nil {
		return err
	}
	for _, index := range indexes {
		if err = r.c.Do(ctx, "FT.DROPINDEX", index).Err(); err != nil {
			return err
		}
	}
	return r.c.FlushDB(ctx).Err()
}
func (r *redisRunner) reset(ctx context.Context, f fixture, indexed bool) error {
	if err := r.clear(ctx); err != nil {
		return err
	}
	r.shapes = nil
	if !indexed {
		return nil
	}
	args := []any{"FT.CREATE", index, "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA"}
	for _, c := range f.Cols {
		kind := "NUMERIC"
		if c.Kind == "text" {
			kind = "TAG"
		}
		args = append(args, c.Name, kind)
	}
	if err := r.c.Do(ctx, args...).Err(); err != nil {
		return err
	}
	return r.checkIndex(ctx, index, f, true)
}
func replyValue(v any, key string) any {
	switch x := v.(type) {
	case map[any]any:
		return x[key]
	case map[string]any:
		return x[key]
	case []any:
		for i := 0; i+1 < len(x); i += 2 {
			if x[i] == key {
				return x[i+1]
			}
		}
	}
	return nil
}
func (r *redisRunner) checkIndex(ctx context.Context, index string, f fixture, indexed bool) error {
	info, err := r.c.Do(ctx, "FT.INFO", index).Result()
	if err != nil {
		return err
	}
	attrs, ok := replyValue(info, "attributes").([]any)
	if !ok {
		return errors.New("missing Search attributes")
	}
	seen := map[string]string{}
	for _, a := range attrs {
		name, _ := replyValue(a, "identifier").(string)
		kind, _ := replyValue(a, "type").(string)
		seen[name] = kind
	}
	for _, c := range f.Cols {
		kind := "NUMERIC"
		if c.Kind == "text" {
			kind = "TAG"
		}
		if indexed && seen[c.Name] != kind {
			return fmt.Errorf("index coverage mismatch for %s", c.Name)
		}
	}
	return nil
}
func (r *redisRunner) ready(ctx context.Context, index string, n int) error {
	until := time.Now().Add(time.Minute)
	for time.Now().Before(until) {
		v, err := r.c.Do(ctx, "FT.SEARCH", index, "*", "NOCONTENT", "LIMIT", 0, 0).Result()
		if err != nil {
			return err
		}
		count := replyValue(v, "total_results")
		if a, ok := v.([]any); ok && len(a) > 0 {
			count = a[0]
		}
		if count == int64(n) {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("Search visibility timeout")
}
func encodedRESPBytes(args []any) int {
	n := 1 + len(strconv.Itoa(len(args))) + 2
	for _, arg := range args {
		var b int
		switch v := arg.(type) {
		case []byte:
			b = len(v)
		case string:
			b = len(v)
		default:
			b = len(fmt.Sprint(arg))
		}
		n += 1 + len(strconv.Itoa(b)) + 2 + b + 2
	}
	return n
}
func keysBytes(lo, hi int) int {
	n := 0
	for i := lo; i < hi; i++ {
		n += len(key(i))
	}
	return n
}
func typedPayloadOriginal(f fixture, lo, hi int) []byte {
	n := hi - lo
	p := binary.BigEndian.AppendUint16([]byte{2}, uint16(len(f.Cols)))
	valid := bytes.Repeat([]byte{255}, (n+7)/8)
	if n%8 != 0 {
		valid[len(valid)-1] = byte((1 << uint(n%8)) - 1)
	}
	for j, c := range f.Cols {
		p = binary.BigEndian.AppendUint16(p, uint16(len(c.Name)))
		p = append(p, c.Name...)
		kind := byte(1)
		if c.Kind == "i32" || c.Kind == "date" {
			kind = 5
		}
		if c.Kind == "text" {
			kind = 2
		}
		p = append(p, kind)
		p = append(p, valid...)
		if kind == 2 {
			offset := uint32(0)
			for i := lo; i < hi; i++ {
				p = binary.LittleEndian.AppendUint32(p, offset)
				offset += uint32(len(f.Rows[i][j].(string)))
			}
			p = binary.LittleEndian.AppendUint32(p, offset)
			p = binary.LittleEndian.AppendUint32(p, offset)
			for i := lo; i < hi; i++ {
				p = append(p, f.Rows[i][j].(string)...)
			}
		} else {
			for i := lo; i < hi; i++ {
				v, err := strconv.ParseInt(native(f.Rows[i][j]), 10, 64)
				if err != nil {
					panic(err)
				}
				if kind == 5 {
					p = binary.LittleEndian.AppendUint32(p, uint32(v))
				} else {
					p = binary.LittleEndian.AppendUint64(p, uint64(v))
				}
			}
		}
	}
	return p
}

// Current runs retain typed numeric values; the original encoder remains only
// as an explicit profiling control and in sealed historical source archives.
func fixtureNumeric(v any) int64 {
	switch x := v.(type) {
	case int32:
		return int64(x)
	case int64:
		return x
	case pgtype.Date:
		return x.Time.Unix() / 86400
	case pgtype.Timestamp:
		return x.Time.UnixMicro()
	default:
		panic(fmt.Sprintf("unsupported numeric fixture type %T", v))
	}
}
func typedPayloadDirect(f fixture, lo, hi int) []byte {
	n := hi - lo
	p := binary.BigEndian.AppendUint16([]byte{2}, uint16(len(f.Cols)))
	valid := bytes.Repeat([]byte{255}, (n+7)/8)
	if n%8 != 0 {
		valid[len(valid)-1] = byte((1 << uint(n%8)) - 1)
	}
	for j, c := range f.Cols {
		p = binary.BigEndian.AppendUint16(p, uint16(len(c.Name)))
		p = append(p, c.Name...)
		kind := byte(1)
		if c.Kind == "i32" || c.Kind == "date" {
			kind = 5
		}
		if c.Kind == "text" {
			kind = 2
		}
		p = append(p, kind)
		p = append(p, valid...)
		if kind == 2 {
			var off uint32
			for i := lo; i < hi; i++ {
				p = binary.LittleEndian.AppendUint32(p, off)
				off += uint32(len(f.Rows[i][j].(string)))
			}
			p = binary.LittleEndian.AppendUint32(p, off)
			p = binary.LittleEndian.AppendUint32(p, off)
			for i := lo; i < hi; i++ {
				p = append(p, f.Rows[i][j].(string)...)
			}
		} else {
			for i := lo; i < hi; i++ {
				v := fixtureNumeric(f.Rows[i][j])
				if kind == 5 {
					p = binary.LittleEndian.AppendUint32(p, uint32(v))
				} else {
					p = binary.LittleEndian.AppendUint64(p, uint64(v))
				}
			}
		}
	}
	return p
}
func (r *redisRunner) load(ctx context.Context, f fixture, mode string) (float64, error) {
	return r.loadWithTypedEncoder(ctx, f, mode, typedPayloadDirect)
}
func (r *redisRunner) loadWithTypedEncoder(ctx context.Context, f fixture, mode string, encode func(fixture, int, int) []byte) (float64, error) {
	var encoding time.Duration
	r.shapes = nil
	for lo := 0; lo < len(f.Rows); {
		if mode == "module-typed" || mode == "module-ipc" {
			l, err := r.discover(ctx)
			if err != nil {
				return 0, err
			}
			ceiling := l.HashRows
			command := "ARROW.HSET.TYPED"
			if mode == "module-ipc" {
				ceiling = l.IPCRows
				command = "ARROW.HSET.IPC"
			}
			n := min(clientRows, ceiling, l.Values/len(f.Cols), len(f.Rows)-lo)
			if n < 1 {
				return 0, errors.New("budgets cannot fit one row")
			}
			start := time.Now()
			var payload []byte
			for {
				if mode == "module-ipc" {
					payload, err = arrowPayload(f, lo, lo+n)
				} else {
					payload = encode(f, lo, lo+n)
				}
				if err != nil {
					return 0, err
				}
				if len(payload)+keysBytes(lo, lo+n) <= l.Bytes {
					break
				}
				n /= 2
				if n < 1 {
					return 0, errors.New("row exceeds byte budget")
				}
			}
			args := []any{command, payload}
			for i := lo; i < lo+n; i++ {
				args = append(args, key(i))
			}
			encoding += time.Since(start)
			value, err := r.c.Do(ctx, args...).Result()
			if err != nil {
				return 0, err
			}
			if mode == "module-ipc" {
				if value != int64(n) {
					return 0, fmt.Errorf("IPC receipt %v", value)
				}
			} else {
				a, ok := value.([]any)
				if !ok || len(a) != 4 || a[0] != int64(n) || a[1] != "ok" {
					return 0, fmt.Errorf("typed receipt %v", value)
				}
			}
			r.shapes = append(r.shapes, commandShape{command, n, len(payload) + keysBytes(lo, lo+n)})
			lo += n
		} else {
			start := time.Now()
			var p redis.Pipeliner
			if mode == "native-tx" {
				p = r.c.TxPipeline()
			} else {
				p = r.c.Pipeline()
			}
			n, total := 0, 0
			if mode == "native-tx" {
				total = encodedRESPBytes([]any{"MULTI"}) + encodedRESPBytes([]any{"EXEC"})
			}
			for i := lo; i < min(lo+clientRows, len(f.Rows)); i++ {
				args := []any{"HSET", key(i)}
				for j, c := range f.Cols {
					args = append(args, c.Name, native(f.Rows[i][j]))
				}
				size := encodedRESPBytes(args)
				if n > 0 && total+size > clientBytes {
					break
				}
				if size > clientBytes {
					return 0, errors.New("native row exceeds buffer budget")
				}
				p.HSet(ctx, key(i), args[2:]...)
				total += size
				n++
			}
			encoding += time.Since(start)
			replies, err := p.Exec(ctx)
			if err != nil {
				return 0, err
			}
			for _, reply := range replies {
				if n, e := reply.(*redis.IntCmd).Result(); e != nil || n != int64(len(f.Cols)) {
					return 0, fmt.Errorf("HSET receipt %d: %v", n, e)
				}
			}
			r.shapes = append(r.shapes, commandShape{mode, n, total})
			lo += n
		}
	}
	return encoding.Seconds(), nil
}
func (r *redisRunner) read(ctx context.Context, f fixture, mode string) ([][]string, error) {
	r.shapes = nil
	out := make([][]string, 0, len(f.Rows))
	fields := names(f)
	for lo := 0; lo < len(f.Rows); {
		n := min(clientRows, len(f.Rows)-lo)
		if strings.HasPrefix(mode, "module-") {
			l, err := r.discover(ctx)
			if err != nil {
				return nil, err
			}
			n = min(n, l.ReadRows, l.Values/(len(f.Cols)+1))
			if n < 1 {
				return nil, errors.New("read value budget too small")
			}
			args := []any{"ARROW.HMGET", f.Packed}
			for i := lo; i < lo+n; i++ {
				args = append(args, key(i))
			}
			data, err := r.c.Do(ctx, args...).Text()
			if err != nil {
				return nil, err
			}
			if len(data) > l.ReplyBytes {
				return nil, errors.New("reply exceeded advertised budget")
			}
			reader, err := ipc.NewReader(strings.NewReader(data))
			if err != nil {
				return nil, err
			}
			for reader.Next() {
				rec := reader.RecordBatch()
				for row := 0; row < int(rec.NumRows()); row++ {
					if !bytes.Equal(rec.Column(0).(*array.Binary).Value(row), []byte(key(len(out)))) {
						reader.Release()
						return nil, errors.New("Arrow key order mismatch")
					}
					values := make([]string, len(f.Cols))
					for j := range values {
						col := rec.Column(j + 1).(*array.Binary)
						if col.IsNull(row) {
							reader.Release()
							return nil, errors.New("unexpected null")
						}
						values[j] = string(col.Value(row))
					}
					out = append(out, values)
				}
			}
			err = reader.Err()
			reader.Release()
			if err != nil {
				return nil, err
			}
			r.shapes = append(r.shapes, commandShape{"ARROW.HMGET", n, len(data)})
		} else {
			p := r.c.Pipeline()
			total := 0
			n = 0
			for i := lo; i < min(lo+clientRows, len(f.Rows)); i++ {
				args := []any{"HMGET", key(i)}
				for _, field := range fields {
					args = append(args, field)
				}
				size := encodedRESPBytes(args)
				if n > 0 && total+size > clientBytes {
					break
				}
				p.HMGet(ctx, key(i), fields...)
				total += size
				n++
			}
			replies, err := p.Exec(ctx)
			if err != nil {
				return nil, err
			}
			for _, reply := range replies {
				values, err := reply.(*redis.SliceCmd).Result()
				if err != nil {
					return nil, err
				}
				row := make([]string, len(values))
				for j, v := range values {
					var ok bool
					row[j], ok = v.(string)
					if !ok {
						return nil, fmt.Errorf("unexpected HMGET %T", v)
					}
				}
				out = append(out, row)
			}
			r.shapes = append(r.shapes, commandShape{"HMGET pipeline", n, total})
		}
		lo += n
	}
	return out, nil
}
func (r *redisRunner) stats(ctx context.Context) (map[string]int64, error) {
	text, err := r.c.Info(ctx, "commandstats").Result()
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "cmdstat_") {
			continue
		}
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		for _, field := range strings.Split(rest, ",") {
			if strings.HasPrefix(field, "calls=") {
				n, e := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(field, "calls=")), 10, 64)
				if e != nil {
					return nil, e
				}
				out[strings.TrimPrefix(name, "cmdstat_")] = n
			}
		}
	}
	return out, nil
}
func delta(before, after map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for k, n := range after {
		if n > before[k] {
			out[k] = n - before[k]
		}
	}
	return out
}
