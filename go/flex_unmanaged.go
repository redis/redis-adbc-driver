// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// flexMembershipField names the one attribute of the membership index that
// unmanaged Arrow creation and replacement build in Flex mode. Search on Flex
// refuses NOINDEX ("Disk index does not support NOINDEX fields"), so the
// attribute is a TAG on a field that no row has: unmanaged creation rejects
// column names beginning with "__". Search still counts every HASH under the
// prefix as a document, and no application value is indexed.
const flexMembershipField = "__adbc_membership"

// unmanagedMembershipSchema returns the SCHEMA arguments of the membership
// index that unmanaged Arrow creation and replacement build: the first
// column's field as a NOINDEX TAG, or flexMembershipField in Flex mode.
func (s *store) unmanagedMembershipSchema(meta *tableMeta) []any {
	if s.flexEnabled() {
		return []any{flexMembershipField, "TAG"}
	}
	return []any{meta.Columns[0].field(), "TAG", "NOINDEX"}
}

// unmanagedMembershipAttr reports whether attrs describe exactly the index
// unmanagedMembershipSchema builds, and whether its options are unchanged.
func (s *store) unmanagedMembershipAttr(meta *tableMeta, attrs []indexAttr) (shape, options bool) {
	field, flag := meta.Columns[0].field(), "NOINDEX"
	if s.flexEnabled() {
		field, flag = flexMembershipField, ""
	}
	if len(attrs) != 1 || attrs[0].identifier != field || attrs[0].name != field || attrs[0].typ != "TAG" ||
		flag != "" && !slices.Contains(attrs[0].options, flag) {
		return false, false
	}
	for _, option := range attrs[0].options {
		if option != "SEPARATOR ," && (flag == "" || option != flag) {
			return true, false
		}
	}
	return true, true
}

// Flex has no driver-owned row-ID directory for unmanaged data. Enumerate HASH
// candidates with SCAN, but let the application index decide membership using
// singleton INKEYS counts. This preserves FILTERs without cursors, offsets,
// sortable attributes or a server result cap. Deduplication retains one entry
// per observed key; source values remain live and do not acquire snapshots.
type flexUnmanagedScan struct {
	partition      *unmanagedPartitionBucket
	pointRead      *unmanagedProjectionRead
	store          *store
	meta           *tableMeta
	scan           *keyScan
	prefix         int
	pending        []string
	seen           map[string]bool
	direct, closed bool
}

func (d *flexUnmanagedScan) close() {
	d.closed = true
	d.scan = nil
	d.pending = nil
	d.seen = nil
}

const flexUnmanagedBatchRows = 128
const flexUnmanagedBatchBytes = 1 << 20

func unmanagedExactKeyType(t ColType) bool {
	// SQL equality can ignore CHAR padding or normalize typed aliases.
	return t.Kind == KindString && !t.isChar() && t.Alias == "" && !t.taggedNested()
}

func unmanagedKeyInScope(meta *tableMeta, key string) bool {
	if !unmanagedSourceKey(key) {
		return false
	}
	if !meta.UnmanagedForeign {
		return isRowKey(meta.prefix(), key)
	}
	return slices.ContainsFunc(meta.UnmanagedPrefixes, func(prefix string) bool {
		return strings.HasPrefix(key, prefix)
	})
}

func localUnmanagedKey(expr Expr) bool {
	ref, ok := expr.(*ColumnRef)
	return ok && ref.Name == keyField && ref.Outer == 0 && ref.item == "" && ref.whole == nil && ref.outerAgg == nil
}

func flexKeyConstant(expr Expr) bool {
	switch expr.(type) {
	case *Literal, *Param:
		return true
	default:
		return false
	}
}

func flexUnmanagedArrayKeys(env *evalEnv, f *Func) ([]Value, bool) {
	if f.Name != "__ARRAY_COMPARE" || len(f.Args) != 4 || !localUnmanagedKey(f.Args[0]) {
		return nil, false
	}
	op, opOK := f.Args[2].(*Literal)
	all, allOK := f.Args[3].(*Literal)
	if !opOK || op.V.S != "=" || !allOK || all.V.I != 0 {
		return nil, false
	}
	array := f.Args[1]
	if list, ok := array.(*Func); ok && list.Name == "__ARRAY" {
		if len(list.Args) > flexUnmanagedBatchRows {
			return nil, false
		}
		for _, arg := range list.Args {
			if !flexKeyConstant(arg) {
				return nil, false
			}
		}
	} else if !flexKeyConstant(array) {
		return nil, false
	}
	v, err := env.eval(array)
	if err != nil {
		return nil, false
	}
	if v.Null {
		return nil, true
	}
	if v.T.Kind != KindArray || !unmanagedExactKeyType(v.T.element()) {
		return nil, false
	}
	return v.fields(), true
}

func flexUnmanagedORKeys(env *evalEnv, expr Expr) ([]Value, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.Op != "OR" || b.keyDemand {
		return nil, false
	}
	var values []Value
	pending := []Expr{expr}
	for visited := 0; len(pending) > 0; visited++ {
		// A binary OR of N arms has 2*N-1 nodes.
		if visited >= 2*flexUnmanagedBatchRows-1 {
			return nil, false
		}
		arm := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if b, ok := arm.(*Binary); ok && b.Op == "OR" && !b.nested && !b.keyDemand {
			pending = append(pending, b.R, b.L)
			continue
		}
		// A leading false equality short-circuits the rest of this arm.
		// A NULL equality does not short-circuit, so keep the scan in that case.
		hasResidual := false
		for b, ok := arm.(*Binary); ok && b.Op == "AND"; b, ok = arm.(*Binary) {
			arm = b.L
			hasResidual = true
		}
		ref, op, other, ok := comparison(arm)
		if !ok || op != "=" || !localUnmanagedKey(ref) || !flexKeyConstant(other) {
			return nil, false
		}
		v, err := env.eval(other)
		if err != nil || v.Null && hasResidual {
			return nil, false
		}
		values = append(values, v)
	}
	return values, true
}

// Read one bounded batch of byte-exact keys for an IN list, equality ANY,
// or an OR of key-guarded arms. The application index still proves membership
// and the full SQL predicate still runs on fetched rows.
func flexExplicitUnmanagedKeys(meta *tableMeta, env *evalEnv, expr Expr) ([]string, bool) {
	var values []Value
	var ok bool
	if f, isFunc := expr.(*Func); isFunc {
		values, ok = flexUnmanagedArrayKeys(env, f)
	} else {
		values, ok = flexUnmanagedORKeys(env, expr)
	}
	if !ok || len(values) > flexUnmanagedBatchRows {
		return nil, false
	}
	var keys []string
	seen := make(map[string]bool)
	bytes := 0
	for _, value := range values {
		if !value.Null && !unmanagedExactKeyType(value.T) {
			return nil, false
		}
		if value.Null || seen[value.S] || !unmanagedKeyInScope(meta, value.S) {
			continue
		}
		bytes += len(value.S) + len(meta.index()) + 128
		if bytes > flexUnmanagedBatchBytes {
			return nil, false
		}
		seen[value.S] = true
		keys = append(keys, value.S)
	}
	return keys, true
}

func (d *flexUnmanagedScan) next(ctx context.Context) (keys []string, rows []aggRow, err error) {
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	if d.closed {
		return nil, nil, io.EOF
	}
	if err := cancelled(ctx); err != nil {
		return nil, nil, err
	}
	if err := d.store.checkKeys(ctx, d.meta, false); err != nil {
		return nil, nil, err
	}
	if err := d.checkIndex(ctx); err != nil {
		return nil, nil, err
	}
	for len(d.pending) == 0 {
		if d.direct {
			return nil, nil, io.EOF
		}
		if d.scan == nil {
			if d.prefix >= len(d.meta.UnmanagedPrefixes) {
				return nil, nil, io.EOF
			}
			prefix := d.meta.UnmanagedPrefixes[d.prefix]
			client := d.store.client
			if d.partition != nil {
				client = d.store.redis(ctx)
			}
			d.scan, err = (&hashConn{client: client}).scanKeys(ctx, prefix, "hash")
			if err != nil {
				return nil, nil, err
			}
			d.scan.match = retainedByteGlob(prefix)
		}
		page, done, err := d.scan.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		if d.partition != nil {
			if err := d.partition.scanPage(len(page)); err != nil {
				return nil, nil, err
			}
		}
		prefix := d.meta.UnmanagedPrefixes[d.prefix]
		for _, key := range page {
			if !strings.HasPrefix(key, prefix) || !unmanagedSourceKey(key) {
				return nil, nil, errorf(adbc.StatusInvalidData, "unmanaged source SCAN returned an out-of-scope key")
			}
			if d.partition != nil {
				if len(key) > unmanagedPartitionMaxKeyBytes {
					return nil, nil, stateErrorf("53200", "unmanaged partition source key exceeds 1 MiB")
				}
				if !d.partition.owns(key) {
					continue
				}
			}
			if d.seen[key] {
				continue
			}
			if d.partition != nil {
				if err := d.partition.retainKey(key, len(d.seen)); err != nil {
					return nil, nil, err
				}
			}
			d.seen[key] = true
			if !d.meta.UnmanagedForeign && !isRowKey(d.meta.prefix(), key) {
				continue
			}
			d.pending = append(d.pending, key)
		}
		if done {
			d.scan = nil
			d.prefix++
		}
	}
	// Bound both command count and request bytes. Redis SCAN COUNT is a hint;
	// consume a potentially larger scan reply in small membership/fetch batches.
	end, bytes := 0, 0
	for end < len(d.pending) && end < flexUnmanagedBatchRows {
		size := len(d.pending[end]) + len(d.meta.index()) + 128
		if size > 64<<20 {
			return nil, nil, errorf(adbc.StatusInvalidData, "unmanaged source key exceeds 64 MiB request limit")
		}
		if end > 0 && bytes+size > flexUnmanagedBatchBytes {
			break
		}
		bytes += size
		end++
	}
	keys, err = d.store.flexUnmanagedMembers(ctx, d.meta, d.pending[:end], d.direct && end == len(d.pending))
	if err != nil {
		return nil, nil, err
	}
	d.pending = d.pending[end:]
	if d.partition != nil {
		rows, err = d.store.fetchUnmanagedPartitionRows(ctx, keys)
	} else if d.pointRead != nil {
		rows, err = d.pointRead.read(ctx, keys)
	} else {
		rows, err = d.store.fetchKeyRows(ctx, keys, nil)
	}
	if err != nil {
		return nil, nil, err
	}
	// No page may escape after the source definition or catalog lease failed.
	if err := d.checkIndex(ctx); err != nil {
		return nil, nil, err
	}
	if err := d.store.checkKeys(ctx, d.meta, false); err != nil {
		return nil, nil, err
	}
	return keys, rows, nil
}

func (d *flexUnmanagedScan) checkIndex(ctx context.Context) error {
	if d.partition == nil {
		return d.store.checkUnmanagedIndex(ctx, d.meta)
	}
	info, err := d.store.unmanagedIndexInfo(ctx, d.meta)
	if err != nil {
		return err
	}
	if retainedSourceIdentity(d.meta, info) != d.partition.target {
		return errorf(adbc.StatusInvalidState, "unmanaged partition source definition changed; regenerate partitions")
	}
	return nil
}

func (s *store) flexUnmanagedMembers(ctx context.Context, meta *tableMeta, keys []string, explicitKeys bool) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	node, err := s.search(ctx, meta.index())
	if err != nil {
		return nil, err
	}
	client, ok := node.c.(interface{ Pipeline() goredis.Pipeliner })
	if !ok {
		return nil, errorf(adbc.StatusIO, "unmanaged membership requires a pipeline-capable Search client")
	}
	pipe := client.Pipeline()
	commands := make([]*goredis.Cmd, len(keys))
	for i, key := range keys {
		if !unmanagedSourceKey(key) {
			return nil, errorf(adbc.StatusInvalidArgument, "unmanaged row overlaps driver storage")
		}
		commands[i] = goredis.NewCmd(ctx, "FT.SEARCH", meta.index(), "*", "INKEYS", 1, key, "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2)
		_ = pipe.Process(ctx, onceCmd{commands[i]})
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, wrapRedis(err, "Flex unmanaged membership check failed")
	}
	var members, misses []string
	for i, command := range commands {
		reply, err := command.Result()
		if err != nil {
			return nil, wrapRedis(err, "Flex unmanaged membership check failed")
		}
		if snapshotReplyWarning(reply) {
			return nil, errorf(adbc.StatusIO, "Flex unmanaged membership returned a partial-result warning")
		}
		n, err := parseSearchCount(reply)
		if err != nil {
			return nil, err
		}
		switch n {
		case 0:
			misses = append(misses, keys[i])
		case 1:
			members = append(members, keys[i])
		default:
			return nil, errorf(adbc.StatusIO, "invalid Flex unmanaged singleton membership count")
		}
	}
	// Unmanaged partitions also use this check in RAM mode, where a zero
	// INKEYS count is sufficient.
	if !s.flexEnabled() || len(misses) == 0 {
		return members, nil
	}
	return s.resolveFlexInkeysMisses(ctx, node, meta.index(), members, misses, explicitKeys)
}
