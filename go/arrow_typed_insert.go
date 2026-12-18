// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	goredis "github.com/redis/go-redis/v9"
)

type typedSourceColumn struct {
	meta   columnMeta
	values arrow.Array
	kind   byte
}

func typedSourceKind(a arrow.Array, c columnMeta) byte {
	if c.Encoding == "text" || c.Type.Alias != "" || c.Type.Fixed || c.Type.Length > 0 || c.Type.Precision != 0 || c.MissingThrough != 0 || c.Identity != "" || !arrow.TypeEqual(a.DataType(), c.Type.ArrowType()) {
		return 0
	}
	switch a.(type) {
	case *array.Int64, *array.Timestamp, *array.Time64:
		return 1
	case *array.String:
		if c.Type.Kind == KindString {
			return 2
		}
	case *array.Binary:
		return 3
	case *array.Boolean:
		return 4
	case *array.Int32, *array.Date32, *array.Time32:
		return 5
	case *array.Int16:
		return 6
	}
	return 0
}

// Column buffers remain typed through encoding; no per-row Value/string image
// is built. Values stored by the module retain the native source representation.
func encodeTypedSource(columns []typedSourceColumn, first, n, budget int) ([]byte, bool) {
	p := []byte{2, byte(len(columns) >> 8), byte(len(columns))}
	for _, col := range columns {
		a := col.values
		bitmap := make([]byte, (n+7)/8)
		for i := range n {
			if !a.IsNull(first + i) {
				bitmap[i/8] |= 1 << uint(i%8)
			}
		}
		name := col.meta.field()
		if len(name) == 0 || len(name) > 1024 || len(p)+3+len(name)+len(bitmap) > budget {
			return nil, false
		}
		p = binary.BigEndian.AppendUint16(p, uint16(len(name)))
		p = append(p, name...)
		p = append(p, col.kind)
		p = append(p, bitmap...)
		if col.kind == 2 || col.kind == 3 {
			var offsets []int32
			var data []byte
			slice := array.NewSlice(a, int64(first), int64(first+n))
			switch v := slice.(type) {
			case *array.String:
				offsets, data = v.ValueOffsets(), v.ValueBytes()
			case *array.Binary:
				offsets, data = v.ValueOffsets(), v.ValueBytes()
			}
			if len(p)+(n+1)*4+4+len(data) > budget {
				slice.Release()
				return nil, false
			}
			base := offsets[0]
			for _, off := range offsets {
				p = binary.LittleEndian.AppendUint32(p, uint32(off-base))
			}
			p = binary.LittleEndian.AppendUint32(p, uint32(len(data)))
			p = append(p, data...)
			slice.Release()
		} else if col.kind == 4 {
			values := make([]byte, (n+7)/8)
			v := a.(*array.Boolean)
			for i := range n {
				if !a.IsNull(first+i) && v.Value(first+i) {
					values[i/8] |= 1 << uint(i%8)
				}
			}
			if len(p)+len(values) > budget {
				return nil, false
			}
			p = append(p, values...)
		} else {
			width := 8
			if col.kind == 5 {
				width = 4
			} else if col.kind == 6 {
				width = 2
			}
			lo := (a.Data().Offset() + first) * width
			hi := lo + n*width
			if len(p)+n*width > budget {
				return nil, false
			}
			buffers := a.Data().Buffers()
			if len(buffers) < 2 || buffers[1] == nil || lo < 0 || hi > len(buffers[1].Bytes()) {
				return nil, false
			}
			p = append(p, buffers[1].Bytes()[lo:hi]...)
		}
	}
	return p, true
}

// typedSourceLayout checks transport and type eligibility without allocating row images.
func (s *store) typedSourceLayout(ctx context.Context, c *connectionImpl, meta *tableMeta, rec arrow.RecordBatch, mapping []int) (*directRedisClient, *array.String, []typedSourceColumn, bool) {
	direct, ok := c.store.client.(*directRedisClient)
	if !ok || !direct.typedInsert || direct.typedSourceUnavailable.Load() || meta.Live && !direct.typedInsertIf || s.standardArrowProfile || !s.arrowFeatureAvailable(arrowFeatureHashWrite) || s.flexEnabled() && !direct.insertLimits || (!meta.Live && !meta.Unmanaged) || len(mapping) != len(meta.Columns) || rec.NumRows() < 2 || !meta.KeyRows || meta.PrimaryKey != nil {
		return nil, nil, nil, false
	}
	if _, replacement := ctx.Value(unmanagedReplaceKey{}).(*unmanagedReplaceProgress); replacement {
		return nil, nil, nil, false
	}
	var endian [2]byte
	binary.NativeEndian.PutUint16(endian[:], 1)
	if endian[0] != 1 {
		return nil, nil, nil, false
	}
	ki, found := meta.resolve(keyField)
	if !found {
		return nil, nil, nil, false
	}
	var keysArray *array.String
	var columns []typedSourceColumn
	seenFields := map[string]bool{}
	for i, target := range mapping {
		col := meta.Columns[target]
		if target == ki {
			keysArray, _ = rec.Column(i).(*array.String)
			continue
		}
		kind := typedSourceKind(rec.Column(i), col)
		if kind == 0 || seenFields[col.field()] {
			return nil, nil, nil, false
		}
		seenFields[col.field()] = true
		columns = append(columns, typedSourceColumn{col, rec.Column(i), kind})
	}
	if keysArray == nil || len(columns) == 0 || len(columns) > packedHashFields {
		return nil, nil, nil, false
	}
	return direct, keysArray, columns, true
}

type sourceInsertBudget struct{ rows, bytes int }

// Choose only typed-source preflight slices dynamically. Snapshot publication and
// ordinary row conversion retain their bounded 4096-row windows. This budget is
// consumed by the first write of this slice, not cached across requests/shards.
func (s *store) typedSourceConversionWindow(ctx context.Context, c *connectionImpl, meta *tableMeta, rec arrow.RecordBatch, mapping []int, first int64) (int64, *sourceInsertBudget, error) {
	remaining := rec.NumRows() - first
	fallback := min(int64(snapshotIngestConvertRows), remaining)
	_, keys, columns, ok := s.typedSourceLayout(ctx, c, meta, rec, mapping)
	if !ok || remaining < 2 || keys.IsNull(int(first)) {
		return fallback, nil, nil
	}
	key := keys.Value(int(first))
	if !meta.UnmanagedForeign && !isRowKey(meta.prefix(), key) {
		return fallback, nil, nil
	}
	rows, bytes, err := s.arrowInsertLimits(ctx, meta, key, len(columns))
	if err != nil {
		return 0, nil, err
	}
	// Keep the established minimum preflight fence for small requests: a
	// duplicate/invalid row later in that fence must still fail before writing.
	// Actual submissions remain bounded by rows/bytes from this discovery.
	return min(max(int64(rows), int64(snapshotIngestConvertRows)), remaining), &sourceInsertBudget{rows, bytes}, nil
}

// A false result can accompany an acknowledged prefix. The caller converts
// only the remaining slice, preserving input position and never replaying rows.
func (s *store) tryTypedSourceRecord(ctx context.Context, c *connectionImpl, meta *tableMeta, rec arrow.RecordBatch, mapping []int, initial *sourceInsertBudget) (written int64, handled bool, err error) {
	direct, keysArray, columns, ok := s.typedSourceLayout(ctx, c, meta, rec, mapping)
	if !ok {
		return 0, false, nil
	}
	if err := s.checkWritable(ctx, meta); err != nil {
		return 0, true, err
	}
	if meta.UnmanagedForeign && meta.UnmanagedFilter != "" {
		return 0, true, unmanagedUnsupported("INSERT through a filtered foreign index")
	}
	keys := make([]string, int(rec.NumRows()))
	seen := make(map[string]bool, len(keys))
	flex := s.flexEnabled()
	for i := range keys {
		if err := cancelled(ctx); err != nil {
			return 0, true, err
		}
		if keysArray.IsNull(i) {
			return 0, true, notNullErr(keyField, meta.Name)
		}
		key := keysArray.Value(i)
		if !meta.UnmanagedForeign && !isRowKey(meta.prefix(), key) {
			return 0, true, errorf(adbc.StatusInvalidArgument, "__key %q must be a row key under prefix %q (no nested ':')", key, meta.prefix())
		}
		if seen[key] {
			return 0, true, stateErrorf(stateUnique, "duplicate __key %q", key)
		}
		seen[key] = true
		keys[i] = key
		populated := false
		fields, bytes := 0, 0
		for _, col := range columns {
			if col.values.IsNull(i) {
				if !col.meta.Nullable {
					return 0, true, notNullErr(col.meta.Name, meta.Name)
				}
				continue
			}
			populated = true
			if flex {
				fields++
				bytes += len(col.meta.field())
				switch a := col.values.(type) {
				case *array.String:
					bytes += len(a.Value(i))
				case *array.Binary:
					bytes += len(a.Value(i))
				default:
					// Signed 64-bit decimal text needs at most 20 bytes.
					bytes += 20
				}
			}
			if col.meta.Type.Kind == KindTime {
				var ticks int64
				switch a := col.values.(type) {
				case *array.Time32:
					ticks = int64(a.Value(i))
				case *array.Time64:
					ticks = int64(a.Value(i))
				}
				if ticks < 0 || ticks > 86400*unitsPerSecond[col.meta.Type.Unit] {
					return 0, true, stateErr(stateDatetimeRange, "Arrow time is outside the SQL time-of-day range")
				}
			}
		}
		if !populated {
			return 0, true, errorf(adbc.StatusIntegrity, "INSERT would leave HASH %s without fields", key)
		}
		if flex && !flexSourceArrowInsertFits(meta.Live, key, fields, bytes) {
			return 0, false, nil
		}
	}
	rowCtx, err := unmanagedRowContext(ctx, meta, keys)
	if err != nil {
		return 0, true, err
	}
	if meta.Live {
		if err := s.checkLiveIdentity(ctx, meta); err != nil {
			return 0, true, err
		}
	}
	client := s.redis(rowCtx)
	// Preflight the whole conversion slice before any write, including collisions.
	for first := 0; first < len(keys); first += pipelineChunk {
		part := keys[first:min(first+pipelineChunk, len(keys))]
		n, e := client.Exists(rowCtx, part...).Result()
		if e == nil && n == 0 {
			continue
		}
		if e != nil && !redisCrossSlotRefusal(e) {
			return 0, true, wrapRedis(e, "failed to check typed source keys")
		}
		pipe := client.Pipeline()
		cmds := make([]*goredis.IntCmd, len(part))
		for i, k := range part {
			cmds[i] = pipe.Exists(rowCtx, k)
		}
		if _, e := pipe.Exec(rowCtx); e != nil {
			return 0, true, wrapRedis(e, "failed to check typed source keys")
		}
		for i, cmd := range cmds {
			if cmd.Val() != 0 {
				return 0, true, stateErrorf(stateUnique, "__key %q already exists", part[i])
			}
		}
	}
	var registry, image string
	if meta.Live {
		registry = liveRefOf(meta).registry()
		image = meta.liveRegistrationImage
		if image == "" {
			image, err = s.liveIdentity(ctx, meta)
			if err != nil {
				return 0, true, err
			}
		}
	}
	for first := 0; first < len(keys); {
		if err := cancelled(ctx); err != nil {
			return written, true, err
		}
		var batchRows, batchBytes int
		var err error
		if first == 0 && initial != nil {
			batchRows, batchBytes = initial.rows, initial.bytes
		} else {
			batchRows, batchBytes, err = s.arrowInsertLimits(ctx, meta, keys[first], len(columns))
		}
		if err != nil {
			return written, true, err
		}
		n := min(batchRows, len(keys)-first)
		var payload []byte
		for n > 0 {
			budget := batchBytes - len(registry) - len(image) - len(meta.Name) - 32*(n+8)
			for _, key := range keys[first : first+n] {
				budget -= len(key)
			}
			var fits bool
			payload, fits = encodeTypedSource(columns, first, n, budget)
			if fits {
				break
			}
			n /= 2
		}
		if n == 0 {
			return written, false, nil
		}
		chunk := keys[first : first+n]
		rowCtx, err := unmanagedRowContext(ctx, meta, chunk)
		if err != nil {
			return written, true, err
		}
		args := []any{arrowTypedInsertCommand, payload}
		if meta.Live {
			args = []any{arrowTypedInsertIfCommand, "continue", meta.Name, image, payload, registry}
		}
		args = appendRedisStrings(args, chunk)
		reply, e := once(rowCtx, s.redis(rowCtx), args...).Slice()
		if e != nil {
			if typedSourceRefused(e) {
				if !redisCrossSlotRefusal(e) {
					direct.typedSourceUnavailable.Store(true)
				}
				return written, false, nil
			}
			return written, true, wrapRedis(transportContextError(ctx, e), "typed HASH insert failed; source writes may be partially applied")
		}
		if len(reply) != 4 {
			return written, true, errorf(adbc.StatusIO, "invalid typed HASH insert reply")
		}
		count, cok := reply[0].(int64)
		at, aok := reply[2].(int64)
		if !cok || !aok || count < 0 || count > int64(n) {
			return written, true, errorf(adbc.StatusIO, "invalid typed HASH insert count")
		}
		switch reply[1] {
		case "ok":
			if count == int64(n) && at == -1 {
				written += count
				first += n
				continue
			}
		case "changed":
			if meta.Live && count == 0 && at == -1 {
				if e := s.checkLiveIdentity(ctx, meta); e != nil {
					return written, true, e
				}
				return written, true, stateErrorf("40001", "live registration changed during typed insert")
			}
		case "collision":
			if at >= 0 && at < int64(n) && count < int64(n) {
				return written + count, true, stateErrorf(stateUnique, "__key %q already exists", chunk[at])
			}
		case "error":
			if at >= 0 && at < int64(n) && count < int64(n) {
				return written + count, true, wrapRedis(fmt.Errorf("%v", reply[3]), "typed HASH insert failed; source writes may be partially applied")
			}
		}
		return written, true, errorf(adbc.StatusIO, "invalid typed HASH insert outcome")
	}
	return written, true, s.checkKeys(ctx, meta, true)
}

func typedSourceRefused(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	text := strings.ToLower(native.Error())
	return redisCrossSlotRefusal(err) || strings.HasPrefix(text, "err unknown command 'arrow.hset.typed") || strings.HasPrefix(text, "noperm ") && (strings.HasSuffix(text, "'arrow.hset.typed' command") || strings.HasSuffix(text, "'arrow.hset.typed.if' command"))
}

// A typed transport refusal can leave a larger source slice for the ordinary
// path. Never turn that slice into a larger allocation of generic row images.
func convertSourceArrowSlices(rec arrow.RecordBatch, convert func(arrow.RecordBatch) (int64, error)) (int64, error) {
	var written int64
	for first := int64(0); first < rec.NumRows(); first += snapshotIngestConvertRows {
		part := rec.NewSlice(first, min(first+snapshotIngestConvertRows, rec.NumRows()))
		n, err := convert(part)
		part.Release()
		if err != nil {
			if written == 0 {
				return n, err
			}
			return written + max(n, 0), err
		}
		written += n
	}
	return written, nil
}
