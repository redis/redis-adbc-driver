// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const packedHashInsert = "ARROW.HSET"
const packedHashInsertIf = "ARROW.HSET.IF"
const packedHashFields = 128
const packedHashRows = 128

type packedHashWritesKey struct{}

func (c *connectionImpl) packedHashWritesContext(ctx context.Context) context.Context {
	if c.directArrowBackend() {
		return context.WithValue(ctx, packedHashWritesKey{}, c)
	}
	return ctx
}

// The existing writers retain ownership and type validation. This path changes
// only the transport used to create source HASHes on one shard.
func (s *store) writePackedSourceRows(ctx context.Context, meta *tableMeta, rows [][]Value, stopOnError bool) (int64, error) {
	conn, _ := ctx.Value(packedHashWritesKey{}).(*connectionImpl)
	if conn == nil || conn.packedHashWritesUnavailable.Load() || !s.arrowFeatureAvailable(arrowFeatureHashWrite) ||
		len(rows) < 2 || (!meta.Live && !meta.Unmanaged) || (meta.Live && !s.liveExecution) {
		return 0, nil
	}
	flex := s.flexEnabled()
	if flex {
		direct, ok := s.client.(*directRedisClient)
		if !ok || !direct.insertLimits || meta.Live && !direct.packedHashInsertIf || !meta.Live && !direct.packedHashInsert {
			return 0, nil
		}
	}
	ki, ok := meta.resolve(keyField)
	if !ok || len(meta.Columns) <= 1 || len(meta.Columns)-1 > packedHashFields {
		return 0, nil
	}
	header := binary.BigEndian.AppendUint16([]byte{1}, uint16(len(meta.Columns)-1))
	names := make(map[string]struct{}, len(meta.Columns)-1)
	for i, col := range meta.Columns {
		if i == ki {
			continue
		}
		field := col.field()
		if len(field) == 0 || len(field) > 1024 {
			return 0, nil
		}
		if _, exists := names[field]; exists {
			return 0, nil
		}
		names[field] = struct{}{}
		header = binary.BigEndian.AppendUint16(header, uint16(len(field)))
		header = append(header, field...)
	}
	var prefix []any
	var registry string
	guardBytes := 0
	if meta.Live {
		registry = liveRefOf(meta).registry()
		image := meta.liveRegistrationImage
		if image == "" {
			var err error
			image, err = s.liveIdentity(ctx, meta)
			if err != nil {
				return 0, err
			}
		}
		mode := "continue"
		if stopOnError {
			mode = "stop"
		}
		prefix = []any{packedHashInsertIf, mode, meta.Name, image}
		guardBytes = len(registry) + len(meta.Name) + len(image)
	} else {
		prefix = []any{packedHashInsert}
	}
	var written int64
	var payload []byte
	var keys []string
	for start := 0; start < len(rows); {
		if err := cancelled(ctx); err != nil {
			return written, err
		}
		batchRows, batchBytes, err := s.arrowInsertLimits(ctx, meta, rows[start][ki].S, len(meta.Columns)-1)
		if err != nil {
			return written, err
		}
		budget := batchBytes - guardBytes
		if budget <= len(header) {
			return written, errorf(adbc.StatusInvalidArgument, "Arrow request byte budget cannot fit source fields and guard")
		}
		payload = append(payload[:0], header...)
		keys = keys[:0]
		keyBytes := 0
		for _, row := range rows[start:min(start+batchRows, len(rows))] {
			if err := cancelled(ctx); err != nil {
				return written, err
			}
			key := row[ki].S
			before := len(payload)
			rowBudget := budget - keyBytes - len(key)
			complete := true
			for i, col := range meta.Columns {
				if i == ki {
					continue
				}
				var fits bool
				payload, fits = appendPackedHashValue(payload, col, row[i], rowBudget)
				if !fits {
					complete = false
					break
				}
			}
			if !complete || flex && !flexSourceArrowInsertFits(meta.Live, key, len(names), len(header)+len(payload)-before) {
				// Hand the row to the native writer when we cannot prove that
				// its encoded image fits Flex's existing source write bounds.
				payload = payload[:before]
				break
			}
			keys = append(keys, key)
			keyBytes += len(key)
		}
		if len(keys) == 0 {
			return written, nil
		}
		rowCtx, err := unmanagedRowContext(ctx, meta, keys)
		if err != nil {
			return written, err
		}
		args := make([]any, 0, len(prefix)+2+len(keys))
		args = append(args, prefix...)
		args = append(args, payload)
		if meta.Live {
			args = append(args, registry)
		}
		reply, err := once(rowCtx, s.redis(rowCtx), appendRedisStrings(args, keys)...).Slice()
		if err != nil {
			if packedHashInsertRefused(conn, err) {
				return written, nil
			}
			return written, wrapRedis(transportContextError(ctx, err), "packed HASH insert failed; source writes may be partially applied")
		}
		if len(reply) != 4 {
			return written, errorf(adbc.StatusIO, "invalid packed HASH insert reply")
		}
		count, countOK := reply[0].(int64)
		index, indexOK := reply[2].(int64)
		if !countOK || !indexOK || count < 0 || count > int64(len(keys)) {
			return written, errorf(adbc.StatusIO, "invalid packed HASH insert count")
		}
		switch reply[1] {
		case "ok":
			if count == int64(len(keys)) && index == -1 {
				written += count
				start += len(keys)
				continue
			}
		case "changed":
			if meta.Live && count == 0 && index == -1 {
				return written, s.checkLiveIdentity(ctx, meta)
			}
		case "collision", "error":
			if index >= 0 && index < int64(len(keys)) && count < int64(len(keys)) &&
				(!stopOnError || count == index) {
				if reply[1] == "collision" {
					return written + count, stateErrorf(stateUnique, "__key %q already exists", keys[index])
				}
				if message, ok := reply[3].(string); ok {
					return written + count, wrapRedis(errors.New(message), "packed HASH insert failed; source writes may be partially applied")
				}
			}
		}
		return written, errorf(adbc.StatusIO, "invalid packed HASH insert outcome")
	}
	return written, s.checkKeys(ctx, meta, true)
}

// Test the same bounds as the native source writer, using an upper bound on
// HASH field and value bytes. The native writer decides borderline cases and
// retains its error ordering and acknowledgments.
func flexSourceArrowInsertFits(live bool, key string, fields, bytes int) bool {
	call := 32 + 4*32 + len("FCALL") + len(redisFunctionName(keyRowInsertLua)) + 1 + len(key) + 2*32*fields + bytes
	return call <= flexRowCallBytes && (live || flexHashBytes(fields, bytes) < flexInkeysHashBytes)
}

func packedHashInsertRefused(conn *connectionImpl, err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := strings.ToLower(native.Error())
	if strings.HasPrefix(message, "err unknown command 'arrow.hset'") ||
		strings.HasPrefix(message, "err unknown command 'arrow.hset.if'") {
		conn.packedHashWritesUnavailable.Store(true)
		return true
	}
	return redisCrossSlotRefusal(err) || message == "noperm no permissions to access a key" ||
		(strings.HasPrefix(message, "noperm ") &&
			(strings.HasSuffix(message, "'arrow.hset' command") || strings.HasSuffix(message, "'arrow.hset.if' command")))
}

func appendPackedHashValue(dst []byte, col columnMeta, value Value, budget int) ([]byte, bool) {
	if budget-len(dst) < 4 {
		return dst, false
	}
	if value.Null {
		return binary.BigEndian.AppendUint32(dst, ^uint32(0)), true
	}
	if col.Encoding != "text" {
		switch value.T.Kind {
		case KindBool, KindInt16, KindInt32, KindInt64, KindDate, KindTime, KindTimestamp:
			var scratch [20]byte
			raw := strconv.AppendInt(scratch[:0], value.I, 10)
			if len(raw) > budget-len(dst)-4 {
				return dst, false
			}
			return append(binary.BigEndian.AppendUint32(dst, uint32(len(raw))), raw...), true
		}
	}
	raw := col.encode(value, col.TextFormat)
	if len(raw) > budget-len(dst)-4 {
		return dst, false
	}
	return append(binary.BigEndian.AppendUint32(dst, uint32(len(raw))), raw...), true
}
