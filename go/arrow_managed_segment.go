// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"cmp"
	"context"
	"math"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

const arrowManagedSegmentRows = 8192
const arrowManagedSegmentPages = 64

type arrowSegmentBounds struct {
	Rows      int
	Min       int64 `json:",string"`
	Max       int64 `json:",string"`
	HasFilter bool
}

type arrowSegmentProjection struct {
	Data, Filter, Value        string
	Group, Price               string
	PricePrecision, PriceScale int32
	Pages                      []arrowSegmentBounds
}

func arrowSegmentRegistry(data string) string { return snapshotPrefix + "arrow-segments:" + data }
func arrowSegmentKey(prefix string, page int) string {
	return prefix + "arrow-segment:" + strconv.Itoa(page)
}

const snapshotPutArrowSegmentLua = snapshotRowLayoutLua + `
local workspace,token,data,page,payload=ARGV[1],ARGV[2],ARGV[3],ARGV[4],ARGV[5]
if KEYS[1]~='` + snapshotCatalogKey + `' or KEYS[2]~='` + snapshotMetadataGraph + `' or
 KEYS[3]~='` + snapshotPrefix + `arrow-segments:'..data or
 not page or not string.match(page,'^%d+$') or #page>2 or tonumber(page)>=64 or
 not payload or #payload>1048576 then
 return redis.error_reply('invalid Arrow snapshot segment request')
end
local raw=redis.call('HGET',KEYS[1],'w:'..workspace)
local owned=redis.call('HGET',KEYS[2],'d:'..data)
if not raw or not owned then return redis.error_reply('Arrow snapshot generation was reclaimed') end
local w=cjson.decode(raw);local d=cjson.decode(owned)
local t=redis.call('TIME');local now=tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)
if w.state~='staging' or w.token~=token or w.expires<=now or d.state~='live' or d.owner~=workspace or
 not valid_data_prefix(d.prefix,data) or KEYS[4]~=d.prefix..'arrow-segment:'..page then
 return redis.error_reply('Arrow snapshot segment write fence refused')
end
if redis.call('ZCARD',KEYS[3])~=tonumber(page) or redis.call('EXISTS',KEYS[4])~=0 then
 return redis.error_reply('Arrow snapshot segment already registered')
end
if not redis.acl_check_cmd('ARROW.SEGMENT.PUT',KEYS[4],payload) then
 return redis.error_reply('NOPERM Arrow snapshot segment requires ARROW.SEGMENT.PUT')
end
redis.call('ZADD',KEYS[3],tonumber(page),page)
return redis.call('ARROW.SEGMENT.PUT',KEYS[4],payload)
`

var snapshotPutArrowSegment = newRedisFunction(snapshotPutArrowSegmentLua)

// A semicolon-delimited list permits a projection on each managed table
// participating in a set operation. A single table specification is valid.
func arrowProjectionColumns(setting, relation string) (string, bool) {
	for spec := range strings.SplitSeq(setting, ";") {
		if table, columns, ok := strings.Cut(spec, ":"); ok && table == relation {
			return columns, true
		}
	}
	return "", false
}

type arrowProjectionRow struct {
	filter, value, group                      int64
	filterPresent, valuePresent, groupPresent bool
	price                                     *big.Int
}

// The selected projection is derived from the sealed generation's own HASHes.
// The descriptor becomes visible through the ordinary snapshot publication fence.
func (s *store) buildArrowSegmentProjection(ctx context.Context, meta *tableMeta, rows int64) error {
	fields, enabled := arrowProjectionColumns(os.Getenv("REDIS_ARROW_SEGMENT_PROJECTION"), meta.Schema+"."+meta.Name)
	if !enabled || s.flexEnabled() || meta.SnapshotOverlay ||
		len(meta.SnapshotSegments) != 0 || rows <= 0 || rows > arrowManagedSegmentPages*arrowManagedSegmentRows {
		return nil
	}
	direct, ok := s.client.(*directRedisClient)
	if !ok || !direct.segmentReduce {
		return errorf(adbc.StatusNotImplemented, "managed Arrow projection requires the direct Arrow segment module")
	}
	columns := strings.Split(fields, ",")
	if len(columns) != 2 && len(columns) != 4 {
		return errorf(adbc.StatusInvalidArgument, "expected filter and value columns with optional group and decimal price columns")
	}
	fc, fOK := arrowIntegerField(meta, columns[0])
	vc, vOK := arrowIntegerField(meta, columns[1])
	if !fOK || !vOK || fc.field() == vc.field() || fc.Encoding != "" || vc.Encoding != "" {
		return errorf(adbc.StatusInvalidArgument, "managed Arrow projection requires two distinct integer columns")
	}
	data := snapshotDataID(meta.prefix())
	projection := &arrowSegmentProjection{Data: data, Filter: fc.field(), Value: vc.field()}
	scanFields := []string{rowIDField, snapshotDeletedField, projection.Filter, projection.Value}
	var priceType ColType
	if len(columns) == 4 {
		gc, gOK := arrowIntegerField(meta, columns[2])
		price, pOK := meta.column(columns[3])
		if !direct.segmentGroup || !gOK || gc.Encoding != "" || !pOK || price.MissingThrough != 0 ||
			price.Type.Kind != KindDecimal || price.Type.Precision < 1 || price.Type.Precision > 34 ||
			price.Type.Scale < 0 || price.Type.Scale > 18 || slices.Contains(scanFields, gc.field()) ||
			slices.Contains(scanFields, price.field()) {
			return errorf(adbc.StatusInvalidArgument, "managed Arrow grouped projection requires an integer group and decimal price")
		}
		projection.Group, projection.Price = gc.field(), price.field()
		priceType = price.Type
		projection.PricePrecision, projection.PriceScale = priceType.Precision, priceType.Scale
		scanFields = append(scanFields, projection.Group, projection.Price)
	}
	values := make([]arrowProjectionRow, 0, int(rows))
	err := s.walkSnapshotDirectory(ctx, snapshotMembers(data), func(members []string) error {
		pipe := s.redis(ctx).Pipeline()
		reads := make([]*goredis.SliceCmd, 0, len(members))
		for _, member := range members {
			id, err := strconv.ParseInt(member, 10, 64)
			if err != nil || id < 1 || len(member) != 20 {
				pipe.Discard()
				return errorf(adbc.StatusInvalidData, "invalid Arrow projection row directory")
			}
			key := meta.prefix() + strconv.FormatInt(id, 10)
			reads = append(reads, pipe.HMGet(ctx, key, scanFields...))
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
		for i, read := range reads {
			v := read.Val()
			if len(v) != len(scanFields) || v[0] != strings.TrimLeft(members[i], "0") || v[1] != nil {
				return errorf(adbc.StatusInvalidData, "Arrow projection row identity changed")
			}
			var projected arrowProjectionRow
			var err error
			if projected.filter, projected.filterPresent, err = arrowProjectionInteger(v[2]); err != nil {
				return err
			}
			if projected.value, projected.valuePresent, err = arrowProjectionInteger(v[3]); err != nil {
				return err
			}
			if projection.Group != "" {
				projected.group, projected.groupPresent, err = arrowProjectionInteger(v[4])
				if err != nil {
					return err
				}
				if v[5] != nil {
					raw, ok := v[5].(string)
					if !ok {
						return errorf(adbc.StatusInvalidData, "invalid Arrow projection price reply")
					}
					decoded, err := decodeStored(raw, priceType)
					if err != nil {
						return err
					}
					projected.price, _, _ = asDecimal(decoded)
				}
			}
			values = append(values, projected)
		}
		return nil
	})
	if err != nil {
		return wrapRedis(err, "reading sealed Arrow projection")
	}
	if int64(len(values)) != rows {
		return errorf(adbc.StatusInvalidData, "Arrow projection row count changed")
	}
	slices.SortFunc(values, func(a, b arrowProjectionRow) int {
		if a.filterPresent != b.filterPresent {
			if a.filterPresent {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.filter, b.filter)
	})
	scope := snapshotOf(ctx)
	for start := 0; start < len(values); start += arrowManagedSegmentRows {
		index := len(projection.Pages)
		page := values[start:min(start+arrowManagedSegmentRows, len(values))]
		payload, bounds, err := encodeArrowProjection(projection, page)
		if err != nil {
			return err
		}
		args := append(snapshotPutArrowSegment.Args(4), snapshotCatalogKey, snapshotMetadataGraph, arrowSegmentRegistry(data),
			arrowSegmentKey(meta.prefix(), index), scope.id, scope.pin.token, data, index, payload)
		n, err := once(ctx, s.redis(ctx), args...).Int()
		if err != nil {
			return wrapRedis(err, "sealing native Arrow segment")
		}
		if n != len(page) {
			return errorf(adbc.StatusInvalidData, "native Arrow segment row count mismatch")
		}
		projection.Pages = append(projection.Pages, bounds)
	}
	meta.SnapshotArrow = projection
	return nil
}

func arrowProjectionInteger(raw any) (int64, bool, error) {
	if raw == nil {
		return 0, false, nil
	}
	value, ok := raw.(string)
	if !ok {
		return 0, false, errorf(adbc.StatusInvalidData, "invalid Arrow projection integer reply")
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false, errorf(adbc.StatusInvalidData, "invalid Arrow projection integer")
	}
	return n, true, nil
}

func encodeArrowProjection(projection *arrowSegmentProjection, page []arrowProjectionRow) ([]byte, arrowSegmentBounds, error) {
	fields := []arrow.Field{{Name: projection.Filter, Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: projection.Value, Type: arrow.PrimitiveTypes.Int64, Nullable: true}}
	if projection.Group != "" {
		fields = append(fields, arrow.Field{Name: projection.Group, Type: arrow.PrimitiveTypes.Int64, Nullable: true},
			arrow.Field{Name: projection.Price, Type: &arrow.Decimal128Type{Precision: projection.PricePrecision, Scale: projection.PriceScale}, Nullable: true})
	}
	schema := arrow.NewSchema(fields, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	filter, value := builder.Field(0).(*array.Int64Builder), builder.Field(1).(*array.Int64Builder)
	bounds := arrowSegmentBounds{Rows: len(page)}
	for _, r := range page {
		if r.filterPresent {
			filter.Append(r.filter)
			if !bounds.HasFilter {
				bounds.Min = r.filter
			}
			bounds.Max, bounds.HasFilter = r.filter, true
		} else {
			filter.AppendNull()
		}
		if r.valuePresent {
			value.Append(r.value)
		} else {
			value.AppendNull()
		}
		if projection.Group != "" {
			group := builder.Field(2).(*array.Int64Builder)
			price := builder.Field(3).(*array.Decimal128Builder)
			if r.groupPresent {
				group.Append(r.group)
			} else {
				group.AppendNull()
			}
			if r.price != nil {
				price.Append(decimal128.FromBigInt(r.price))
			} else {
				price.AppendNull()
			}
		}

	}
	record := builder.NewRecordBatch()
	defer record.Release()
	var out bytes.Buffer
	writer := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := writer.Write(record); err != nil {
		return nil, bounds, err
	}
	if err := writer.Close(); err != nil {
		return nil, bounds, err
	}
	return out.Bytes(), bounds, nil
}

func (s *store) deleteArrowProjection(ctx context.Context, prefix, id string) error {
	registry := arrowSegmentRegistry(id)
	pages, err := s.client.ZRange(ctx, registry, 0, arrowManagedSegmentPages).Result()
	if err != nil {
		return err
	}
	if len(pages) > arrowManagedSegmentPages {
		return errorf(adbc.StatusInvalidData, "Arrow segment registry exceeds bound")
	}
	keys := make([]string, 0, len(pages)+1)
	for i, page := range pages {
		if page != strconv.Itoa(i) {
			return errorf(adbc.StatusInvalidData, "invalid Arrow segment registry")
		}
		keys = append(keys, arrowSegmentKey(prefix, i))
	}
	if len(keys) == 0 {
		return nil
	}
	// One atomic deletion keeps the registry intact if any key is unauthorized.
	args := make([]any, 0, len(keys)+2)
	args = append(args, "UNLINK")
	for _, key := range keys {
		args = append(args, key)
	}
	args = append(args, registry)
	return s.client.Do(ctx, args...).Err()
}

type arrowReadDefaultsKey struct{}

// Managed reads may use already-published projections by default. Keep
// publishing projections and the broader Arrow compute paths separately gated.
func managedSegmentReadsAllowed(ctx context.Context) bool {
	return arrowReadOptimizationEnabled("REDIS_ARROW_MANAGED_SEGMENTS") && arrowReadDefaultsAllowed(ctx)
}

func arrowReadDefaultsAllowed(ctx context.Context) bool {
	return ctx.Value(arrowReadDefaultsKey{}) != nil || ctx.Value(arrowComputeKey{}) != nil
}

// A snapshot reader can hold the older HASH grants without permission
// to call the optional segment commands or read their physical keys.
func automaticSegmentDenied(ctx context.Context, err error) bool {
	return ctx.Value(arrowReadDefaultsKey{}) != nil && ctx.Value(arrowComputeKey{}) == nil &&
		strings.HasPrefix(err.Error(), "NOPERM ")
}

func arrowReadOptimizationEnabled(name string) bool {
	switch os.Getenv(name) {
	case "", "1":
		return true
	default:
		return false
	}
}

func (e *executor) managedArrowAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if !managedSegmentReadsAllowed(ctx) ||
		len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 || wp.keys != nil || wp.none {
		return nil, false, nil
	}
	m := plan.meta
	p := m.SnapshotArrow
	if p == nil || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || !e.scalarCohortSource(ctx, m) ||
		p.Data != snapshotDataID(m.prefix()) {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentReduce {
		return nil, false, nil
	}
	lo, hi, ok := bindManagedArrowRange(m, p.Filter, arrowWherePredicate(wp), params)
	if !ok {
		return nil, false, nil
	}
	grouped := len(plan.sel.GroupBy) != 0
	if grouped {
		if !direct.segmentGroup {
			return nil, false, nil
		}
		return e.managedArrowGroupAggregate(ctx, plan, p, aggs, params, lo, hi)
	}
	if !directScalarAggregateInputs(aggs) {
		return nil, false, nil
	}
	for _, f := range aggs {
		if f.Name != "COUNT" && f.Name != "SUM" {
			return nil, false, nil
		}
		if !f.Star {
			c, ok := arrowIntegerField(m, f.Args[0].(*ColumnRef).Name)
			if !ok || c.field() != p.Value || c.Encoding != "" {
				return nil, false, nil
			}
		}
	}
	selected, err := p.overlappingPages(*m.SnapshotRows, lo, hi)
	if err != nil {
		return nil, true, err
	}
	var matched, nonnull int64
	var sum big.Int
	e.diagnostics.setPhase("managed_arrow_segment_aggregate")
	for start := 0; start < len(selected); start += 4 {
		batch := selected[start:min(start+4, len(selected))]
		pipe := e.store.redis(ctx).Pipeline()
		cmds := make([]*goredis.Cmd, 0, len(batch))
		for _, i := range batch {
			cmds = append(cmds, pipe.Do(ctx, "ARROW.SEGMENT.REDUCE", arrowSegmentKey(m.prefix(), i), p.Filter, p.Value, lo, hi))
		}
		if _, err := pipe.Exec(ctx); err != nil {
			if automaticSegmentDenied(ctx, err) {
				return nil, false, nil
			}
			return nil, true, arrowHashReadError(ctx, "ARROW.SEGMENT.REDUCE", err)
		}
		for i, cmd := range cmds {
			reply, err := cmd.Slice()
			if err != nil || len(reply) != 4 {
				return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow segment partial")
			}
			scanned, sOK := reply[0].(int64)
			n, nOK := reply[1].(int64)
			nn, nnOK := reply[2].(int64)
			if !sOK || !nOK || !nnOK || scanned != int64(p.Pages[batch[i]].Rows) || nn < 0 || n < nn || n > scanned || (nn == 0) != (reply[3] == nil) {
				return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow segment partial counts")
			}
			matched += n
			nonnull += nn
			if nn > 0 {
				raw, ok := reply[3].(string)
				var partial big.Int
				if _, parsed := partial.SetString(raw, 10); !ok || !parsed || len(raw) > 40 {
					return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow segment partial sum")
				}
				sum.Add(&sum, &partial)
			}
		}
	}
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if metrics, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		metrics.managedSegmentPages.Add(int64(len(selected)))
		metrics.managedSegmentSkipped.Add(int64(len(p.Pages) - len(selected)))
	}
	env := e.newEnv(ctx, m.types(), params)
	results := make(map[*Func]Value, len(aggs))
	for _, f := range aggs {
		acc := newAccumulator(f)
		acc.count = nonnull
		if f.Star {
			acc.count = matched
		}
		if f.Name == "SUM" {
			acc.sum.sum.Set(&sum)
			acc.sum.n = nonnull
		}
		typ, err := inferType(f, m.types(), nil)
		if err != nil {
			return nil, true, err
		}
		r, err := acc.result(env, typ)
		if err != nil {
			return nil, true, err
		}
		results[f] = r
	}
	return []aggGroup{{rep: map[string]Value{}, results: results}}, true, nil
}

func (p *arrowSegmentProjection) overlappingPages(expected, lo, hi int64) ([]int, error) {
	if len(p.Pages) == 0 || len(p.Pages) > arrowManagedSegmentPages {
		return nil, errorf(adbc.StatusInvalidData, "invalid managed Arrow projection manifest")
	}
	var rows int64
	selected := make([]int, 0, len(p.Pages))
	for i, page := range p.Pages {
		if page.Rows < 1 || page.Rows > arrowManagedSegmentRows || page.HasFilter && page.Min > page.Max {
			return nil, errorf(adbc.StatusInvalidData, "invalid managed Arrow segment bounds")
		}
		rows += int64(page.Rows)
		if page.HasFilter && page.Min <= hi && page.Max >= lo {
			selected = append(selected, i)
		}
	}
	if rows != expected {
		return nil, errorf(adbc.StatusInvalidData, "managed Arrow projection row count mismatch")
	}
	return selected, nil
}

func bindManagedArrowRange(meta *tableMeta, field string, expr Expr, params []Value) (int64, int64, bool) {
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	filters, ok := bindArrowComputeFilter(expr, params, func(name string) (int, bool) {
		col, ok := arrowIntegerField(meta, name)
		return 0, ok && col.field() == field && col.Encoding == ""
	})
	if !ok || len(filters) == 0 {
		return 0, 0, false
	}
	for _, f := range filters {
		if f.Value == nil {
			return 0, 0, false
		}
		switch f.Op {
		case "eq":
			lo, hi = max(lo, *f.Value), min(hi, *f.Value)
		case "ge":
			lo = max(lo, *f.Value)
		case "le":
			hi = min(hi, *f.Value)
		default:
			return 0, 0, false
		}
	}
	return lo, hi, lo <= hi
}
