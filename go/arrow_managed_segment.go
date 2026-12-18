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
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

const arrowManagedSegmentRows = 8192
const arrowManagedSegmentPages = 256
const arrowManagedSegmentColumns = 16
const arrowManagedSegmentWideColumns = 24
const arrowManagedSegmentScanColumns = 128
const arrowSegmentPutWideCommand = "ARROW.SEGMENT.SET.V2"
const arrowManagedSegmentBytes = 1 << 20

// Admission for an implicit projection counts projected cells and the sort
// vector. Compact dictionaries have separate, fixed entry and width limits.
const automaticArrowProjectionBytes = 384 << 20
const arrowSegmentStringBytes = 64
const arrowSegmentStringValues = 1024
const arrowSegmentWideStringBytes = 128

type arrowSegmentIntegerBounds struct {
	Min int64 `json:",string"`
	Max int64 `json:",string"`
}

type arrowSegmentBounds struct {
	Rows          int
	IPCBytes      int   `json:",omitempty"`
	Min           int64 `json:",string"`
	Max           int64 `json:",string"`
	HasFilter     bool
	IntegerBounds map[string]arrowSegmentIntegerBounds `json:",omitempty"`
}

type arrowSegmentProjection struct {
	// Scan owns contiguous insertion-ordered V3 pages after the sorted pages.
	Scan                       *arrowSegmentProjection `json:",omitempty"`
	PageStart                  int                     `json:",omitempty"`
	Data, Filter, Value        string
	Group, Price               string
	PricePrecision, PriceScale int32
	Pages                      []arrowSegmentBounds
	Scales                     map[string]int32                      `json:",omitempty"`
	Stats                      map[string]arrowProjectionColumnStats `json:",omitempty"`
	PairStats                  []arrowProjectionPairStats            `json:",omitempty"`
	Strings                    map[string]bool                       `json:",omitempty"`
}

func (p *arrowSegmentProjection) columnScale(name string) (int32, bool) {
	if p.Scales != nil {
		scale, ok := p.Scales[name]
		return scale, ok
	}
	switch {
	case name == p.Filter, name == p.Value, p.Group != "" && name == p.Group:
		return 0, true
	case p.Price != "" && name == p.Price:
		return p.PriceScale, true
	default:
		return 0, false
	}
}

func arrowSegmentRegistry(data string) string { return snapshotPrefix + "arrow-segments:" + data }
func arrowSegmentKey(prefix string, page int) string {
	return prefix + "arrow-segment:" + strconv.Itoa(page)
}

const snapshotPutArrowSegmentLua = snapshotRowLayoutLua + `
local workspace,token,data,page,payload=ARGV[1],ARGV[2],ARGV[3],ARGV[4],ARGV[5]
local command = 'ARROW.SEGMENT.SET'
if ARGV[6] == 'scan' then command = 'ARROW.SEGMENT.SET.V3'
elseif ARGV[6] == 'wide' then command = '` + arrowSegmentPutWideCommand + `'
elseif ARGV[6] and ARGV[6] ~= 'narrow' then return redis.error_reply('invalid Arrow snapshot segment width') end
if KEYS[1]~='` + snapshotCatalogKey + `' or KEYS[2]~='` + snapshotMetadataGraph + `' or
 KEYS[3]~='` + snapshotPrefix + `arrow-segments:'..data or
 not page or not string.match(page,'^%d+$') or #page>3 or tonumber(page)>=256 or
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
if not redis.acl_check_cmd('ZCARD',KEYS[3]) or not redis.acl_check_cmd('EXISTS',KEYS[4]) or
 not redis.acl_check_cmd('ZADD',KEYS[3],tonumber(page),page) then
 return redis.error_reply('NOPERM Arrow snapshot segment requires page registry permissions')
end
if redis.call('ZCARD',KEYS[3])~=tonumber(page) or redis.call('EXISTS',KEYS[4])~=0 then
 return redis.error_reply('Arrow snapshot segment already registered')
end
if not redis.acl_check_cmd(command,KEYS[4],payload) then
 return redis.error_reply('NOPERM Arrow snapshot segment requires '..command)
end
redis.call('ZADD',KEYS[3],tonumber(page),page)
return redis.call(command,KEYS[4],payload)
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

// Ingest buffers only projected columns. One order vector lets every
// column share the sort on the leading field.
type arrowProjectionBuffer struct {
	prefix     string
	projection *arrowSegmentProjection
	columns    []arrowProjectionColumn
	rows       int
	pageRows   int
	automatic  bool
	insertion  bool
}

type arrowProjectionColumn struct {
	meta      columnMeta
	index     int
	wideText  bool
	values    []arrowProjectionCell
	stringIDs map[string]int
	strings   []string
	textBytes int
	textWidth int
}

type arrowProjectionCell struct {
	value decimal128.Num
	valid bool
}

func (c *arrowProjectionColumn) stringCell(text string) (arrowProjectionCell, bool) {
	if c.wideText {
		if len(text) > arrowSegmentWideStringBytes || !utf8.ValidString(text) {
			return arrowProjectionCell{}, false
		}
		id := len(c.strings)
		c.strings = append(c.strings, text)
		return arrowProjectionCell{value: decimal128.FromI64(int64(id)), valid: true}, true
	}
	if id, ok := c.stringIDs[text]; ok {
		return arrowProjectionCell{value: decimal128.FromI64(int64(id)), valid: true}, true
	}
	if len(text) > arrowSegmentStringBytes || !utf8.ValidString(text) || len(c.strings) == arrowSegmentStringValues {
		return arrowProjectionCell{}, false
	}
	id := len(c.strings)
	c.stringIDs[text] = id
	c.strings = append(c.strings, text)
	return arrowProjectionCell{value: decimal128.FromI64(int64(id)), valid: true}, true
}

// Small dictionaries keep their dictionary IDs across the ingest. When a
// column outgrows that dictionary, retain its values for per-page encoding.
// Previously captured IDs stay valid in both modes.
func (c *arrowProjectionColumn) automaticStringCell(text string, budget int) (arrowProjectionCell, bool) {
	if id, ok := c.stringIDs[text]; ok {
		return arrowProjectionCell{value: decimal128.FromI64(int64(id)), valid: true}, true
	}
	if len(text) > arrowSegmentWideStringBytes || !utf8.ValidString(text) ||
		c.textBytes+len(text)+16 > budget {
		return arrowProjectionCell{}, false
	}
	c.wideText = c.wideText || len(c.strings) >= arrowSegmentStringValues || len(text) > arrowSegmentStringBytes
	id := len(c.strings)
	if !c.wideText {
		c.stringIDs[text] = id
	}
	c.strings = append(c.strings, text)
	c.textBytes += len(text) + 16
	c.textWidth = max(c.textWidth, len(text))
	return arrowProjectionCell{value: decimal128.FromI64(int64(id)), valid: true}, true
}

func (p *arrowProjectionBuffer) capture(rows [][]Value) {
	if p.rows < 0 {
		return
	}
	limit := arrowManagedSegmentPages * p.pageRows
	var textBudget int
	if p.automatic {
		limit = min(limit, (automaticArrowProjectionBytes*3/4)/(24*len(p.columns)+8))
		textBudget = automaticArrowProjectionBytes / (4 * len(p.columns))
	}
	if p.rows+len(rows) > limit {
		p.rows = -1
		p.columns = nil
		return
	}
	for i := 0; i < len(p.columns); i++ {
		column := &p.columns[i]
		column.values = slices.Grow(column.values, len(rows))
		fits := true
		for _, row := range rows {
			v := row[column.index]
			var cell arrowProjectionCell
			if !v.Null {
				cell.valid = true
				switch column.meta.Type.Kind {
				case KindString:
					var ok bool
					if p.automatic {
						cell, ok = column.automaticStringCell(v.S, textBudget)
					} else {
						cell, ok = column.stringCell(v.S)
					}
					if !ok {
						if !p.automatic {
							p.rows, p.columns = -1, nil
							return
						}
						fits = false
					}
				case KindDecimal:
					cell.value = decimal128.FromBigInt(v.D)
				default:
					cell.value = decimal128.FromI64(v.I)
				}
			}
			if !fits {
				break
			}
			column.values = append(column.values, cell)
		}
		if !fits {
			delete(p.projection.Strings, column.meta.field())
			p.columns = slices.Delete(p.columns, i, i+1)
			i--
		}
	}
	if p.automatic && len(p.columns) < 2 {
		p.rows, p.columns = -1, nil
		return
	}
	p.rows += len(rows)
}

func (s *store) newArrowProjection(meta *tableMeta) (*arrowProjectionBuffer, error) {
	fields, enabled := arrowProjectionColumns(os.Getenv("REDIS_ARROW_SEGMENT_PROJECTION"), meta.Schema+"."+meta.Name)
	if !enabled || !s.arrowFeatureAvailable(arrowFeatureSegments) || len(meta.SnapshotSegments) != 0 {
		return nil, nil
	}
	direct, ok := s.client.(*directRedisClient)
	if !ok || !direct.segmentReduce {
		return nil, errorf(adbc.StatusNotImplemented, "managed Arrow projection requires the direct Arrow segment module")
	}
	return buildArrowProjection(meta, direct, strings.Split(fields, ","), false)
}

// Automatic publication applies to new managed Arrow bulk loads. Ordinary
// snapshot publication continues to use only explicitly configured projections.
func (s *store) newIngestArrowProjection(meta *tableMeta) (*arrowProjectionBuffer, error) {
	explicit, err := s.newArrowProjection(meta)
	if explicit != nil || err != nil || !s.fastestArrowProfile() || len(meta.SnapshotSegments) != 0 ||
		meta.Unmanaged || meta.Live || reservedSchema(meta.Schema) {
		return explicit, err
	}
	names := automaticArrowProjectionFields(meta)
	direct, ok := s.client.(*directRedisClient)
	if !ok {
		return nil, nil
	}
	// Capture all supported public columns only when V3 is independently advertised.
	// Keep the historical sorted projection for existing reducers.
	if direct.segmentScan && direct.segmentProject && len(meta.Columns) <= arrowManagedSegmentScanColumns {
		all := append([]string(nil), names...)
		seen := make(map[string]bool)
		for _, name := range all {
			seen[name] = true
		}
		for _, col := range meta.Columns {
			if !seen[col.Name] {
				all = append(all, col.Name)
			}
		}
		if len(all) >= 2 {
			if buffer, err := buildArrowProjection(meta, direct, all, true); err == nil {
				buffer.insertion = true
				return buffer, nil
			}
		}
	}
	if len(names) < 2 {
		return nil, nil
	}
	return buildArrowProjection(meta, s.client.(*directRedisClient), names, true)
}

func automaticArrowProjectionFields(meta *tableMeta) []string {
	var dates, integers, fixed, text []string
	for _, col := range meta.Columns {
		if col.MissingThrough != 0 || col.Encoding != "" || len(col.field()) > 128 ||
			strings.TrimSpace(col.Name) != col.Name {
			continue
		}
		switch kind := col.Type.Kind; {
		case kind == KindDate || kind.isInteger() && strings.Contains(strings.ToLower(col.Name), "date"):
			dates = append(dates, col.Name)
		case kind.isInteger():
			integers = append(integers, col.Name)
		case arrowFixedComparable(col.Type):
			fixed = append(fixed, col.Name)
		case kind == KindString && !col.Type.Fixed && col.Type.Collation == "":
			text = append(text, col.Name)
		}
	}
	if len(dates)+len(integers) == 0 || len(dates)+len(integers)+len(fixed)+len(text) < 2 {
		return nil
	}

	// The first comparable column determines the page order and range
	// bounds. Date columns lead for the most common fact-table scans.
	names := append(dates, integers...)
	names = append(names, fixed...)
	names = append(names, text...)
	return names[:min(len(names), arrowManagedSegmentWideColumns)]
}

func buildArrowProjection(meta *tableMeta, direct *directRedisClient, names []string, automatic bool) (*arrowProjectionBuffer, error) {
	columnLimit := arrowManagedSegmentColumns
	if automatic && direct.segmentScan {
		columnLimit = arrowManagedSegmentScanColumns
	} else if direct.segmentProjectionWide {
		columnLimit = arrowManagedSegmentWideColumns
	}
	if len(names) < 2 || len(names) > columnLimit {
		return nil, errorf(adbc.StatusInvalidArgument, "managed Arrow projection requires 2 to %d columns", columnLimit)
	}
	p := &arrowSegmentProjection{Data: snapshotDataID(meta.prefix()), Scales: make(map[string]int32, len(names))}
	buffer := &arrowProjectionBuffer{prefix: meta.prefix(), projection: p, columns: make([]arrowProjectionColumn, 0, len(names)), automatic: automatic}
	rowBytes, headerBytes := 0, 8192
	for i, name := range names {
		name = strings.TrimSpace(name)
		idx, found := meta.resolve(name)
		var wide bool
		if !found {
			var field string
			field, wide = strings.CutSuffix(name, ":text")
			if wide {
				idx, found = meta.resolve(field)
			}
		}
		if !found || idx >= len(meta.Columns) {
			return nil, errorf(adbc.StatusInvalidArgument, "unknown managed Arrow projection column %q", name)
		}
		col := meta.Columns[idx]
		_, duplicate := p.Scales[col.field()]
		kind := col.Type.Kind
		text := kind == KindString && !col.Type.Fixed && col.Type.Collation == ""
		if col.MissingThrough != 0 || col.Encoding != "" || duplicate || p.Strings[col.field()] || len(col.field()) > 128 ||
			!arrowFixedComparable(col.Type) && !(automatic && direct.segmentScan && kind == KindTimestamp) && !text || wide && !text || i == 0 && kind != KindDate && !kind.isInteger() {
			return nil, errorf(adbc.StatusInvalidArgument, "invalid managed Arrow projection column %q", name)
		}
		column := arrowProjectionColumn{meta: col, index: idx, wideText: wide}
		if text {
			if p.Strings == nil {
				p.Strings = make(map[string]bool)
			}
			p.Strings[col.field()] = true
			rowBytes += 5
			if wide {
				// Every row may add a distinct dictionary entry to the page.
				rowBytes += arrowSegmentWideStringBytes + 4
				headerBytes += 128
			} else {
				column.stringIDs = make(map[string]int)
				headerBytes += (arrowSegmentStringBytes+4)*arrowSegmentStringValues + 128
			}
		} else {
			p.Scales[col.field()] = col.Type.Scale
			// Reserve a full byte per validity bit and account for alignment.
			rowBytes += 9
			if kind == KindDecimal {
				rowBytes += 8
			}
		}
		buffer.columns = append(buffer.columns, column)
	}
	buffer.pageRows = min(arrowManagedSegmentRows, (arrowManagedSegmentBytes-headerBytes)/rowBytes)
	if automatic {
		// The capture budget bounds retained cells while compact dictionary
		// sizes are being learned. Use actual dictionary sizes at sealing.
		buffer.pageRows = arrowManagedSegmentRows
	}
	p.Filter = buffer.columns[0].meta.field()
	if buffer.columns[1].meta.Type.Kind.isInteger() {
		p.Value = buffer.columns[1].meta.field()
	}
	// Preserve the existing four-column group reducer and Q14 fusion layout.
	if len(buffer.columns) >= 4 && direct.segmentGroup {
		group, price := buffer.columns[2].meta, buffer.columns[3].meta
		if group.Type.Kind.isInteger() && price.Type.Kind == KindDecimal {
			p.Group, p.Price = group.field(), price.field()
			p.PricePrecision, p.PriceScale = price.Type.Precision, price.Type.Scale
		}
	}
	return buffer, nil
}

// The projection is attached to validated private HASHes only. Fresh Arrow
// ingest contributes the same authorized row images without reading them back.
func (s *store) buildArrowSegmentProjection(ctx context.Context, meta *tableMeta, rows int64) error {
	if meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || rows <= 0 ||
		rows > arrowManagedSegmentPages*arrowManagedSegmentRows {
		return nil
	}
	scope := snapshotOf(ctx)
	buffer := scope.ingestProjection
	fromIngest := buffer != nil && buffer.prefix == meta.prefix()
	if fromIngest {
		defer func() { scope.ingestProjection = nil }()
	} else {
		var err error
		buffer, err = s.newArrowProjection(meta)
		if buffer == nil || err != nil {
			return err
		}
	}
	if buffer.automatic {
		if buffer.rows < 0 {
			return nil
		}
		buffer.pageRows = buffer.automaticPageRows()
	}
	if buffer.pageRows <= 0 || rows > int64(arrowManagedSegmentPages*buffer.pageRows) {
		return nil
	}
	if !fromIngest {
		if err := s.readArrowProjection(ctx, buffer); err != nil {
			return wrapRedis(err, "reading sealed Arrow projection")
		}
	}
	if buffer.rows < 0 {
		return nil
	}
	if int64(buffer.rows) != rows {
		return errorf(adbc.StatusInvalidData, "Arrow projection row count changed")
	}
	return s.sealArrowProjection(ctx, meta, buffer)
}

// Use actual compact dictionary sizes and a per-row bound for wide text.
// Arrow stores one validity bit per row per column. Keep a fixed allowance
// for rounding and padding the individual IPC buffers.
func (p *arrowProjectionBuffer) automaticPageRows() int {
	rowBytes, headerBytes := 0, 8192
	for _, column := range p.columns {
		headerBytes += 64
		switch column.meta.Type.Kind {
		case KindString:
			rowBytes += 4
			headerBytes += 128 + 4 // Dictionary message and final string offset.
			if column.wideText {
				rowBytes += column.textWidth + 4
			} else {
				for _, entry := range column.strings {
					headerBytes += len(entry) + 4
				}
			}
		case KindDecimal:
			rowBytes += 16
		default:
			rowBytes += 8
		}
	}
	rowBits := 8*rowBytes + len(p.columns)
	return min(arrowManagedSegmentRows, 8*(arrowManagedSegmentBytes-headerBytes)/rowBits)
}

func (s *store) readArrowProjection(ctx context.Context, buffer *arrowProjectionBuffer) error {
	scanFields := []string{rowIDField, snapshotDeletedField}
	for _, col := range buffer.columns {
		scanFields = append(scanFields, col.meta.field())
	}
	return s.walkSnapshotDirectory(ctx, snapshotMembers(buffer.projection.Data), func(members []string) error {
		if buffer.rows < 0 {
			return nil
		}
		pipe := s.redis(ctx).Pipeline()
		reads := make([]*goredis.SliceCmd, 0, len(members))
		for _, member := range members {
			id, err := strconv.ParseInt(member, 10, 64)
			if err != nil || id < 1 || len(member) != 20 {
				pipe.Discard()
				return errorf(adbc.StatusInvalidData, "invalid Arrow projection row directory")
			}
			key := buffer.prefix + strconv.FormatInt(id, 10)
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
			for pos := range buffer.columns {
				column := &buffer.columns[pos]
				raw := v[pos+2]
				if column.meta.Type.Kind == KindString && raw != nil {
					text, ok := raw.(string)
					if !ok {
						return errorf(adbc.StatusInvalidData, "invalid Arrow projection field reply")
					}
					cell, ok := column.stringCell(text)
					if !ok {
						buffer.rows, buffer.columns = -1, nil
						return nil
					}
					column.values = append(column.values, cell)
					continue
				}
				cell, err := decodeArrowProjectionCell(raw, column.meta.Type)
				if err != nil {
					return err
				}
				column.values = append(column.values, cell)
			}
			buffer.rows++
		}
		return nil
	})
}

func decodeArrowProjectionCell(raw any, typ ColType) (arrowProjectionCell, error) {
	if raw == nil {
		return arrowProjectionCell{}, nil
	}
	value, ok := raw.(string)
	if !ok {
		return arrowProjectionCell{}, errorf(adbc.StatusInvalidData, "invalid Arrow projection field reply")
	}
	if typ.Kind == KindDecimal {
		decoded, err := decodeStored(value, typ)
		if err != nil {
			return arrowProjectionCell{}, err
		}
		return arrowProjectionCell{value: decimal128.FromBigInt(decoded.D), valid: true}, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return arrowProjectionCell{}, errorf(adbc.StatusInvalidData, "invalid Arrow projection integer")
	}
	return arrowProjectionCell{value: decimal128.FromI64(n), valid: true}, nil
}

func (s *store) sealArrowProjection(ctx context.Context, meta *tableMeta, buffer *arrowProjectionBuffer) error {
	var sorted *arrowSegmentProjection
	if buffer.insertion {
		legacy := *buffer
		legacy.insertion = false
		copyProjection := *buffer.projection
		legacy.projection = &copyProjection
		legacy.projection.Scales = make(map[string]int32)
		legacy.projection.Strings = make(map[string]bool)
		legacy.columns = nil
		for _, name := range automaticArrowProjectionFields(meta) {
			for _, col := range buffer.columns {
				if col.meta.Name == name {
					legacy.columns = append(legacy.columns, col)
					if col.meta.Type.Kind == KindString {
						legacy.projection.Strings[col.meta.field()] = true
					} else {
						legacy.projection.Scales[col.meta.field()] = col.meta.Type.Scale
					}
				}
			}
		}
		if len(legacy.columns) >= 2 {
			legacy.projection.Filter = legacy.columns[0].meta.field()
			if legacy.columns[1].meta.Type.Kind.isInteger() {
				legacy.projection.Value = legacy.columns[1].meta.field()
			}
			legacy.pageRows = legacy.automaticPageRows()
			if legacy.pageRows > 0 && (buffer.rows+legacy.pageRows-1)/legacy.pageRows+(buffer.rows+buffer.pageRows-1)/buffer.pageRows <= arrowManagedSegmentPages {
				if err := s.sealArrowProjection(ctx, meta, &legacy); err != nil {
					return err
				}
				sorted = meta.SnapshotArrow
				// An automatic optional-command permission refusal leaves no
				// projection. Preserve the original HASH-compatible ingestion.
				if sorted == nil {
					return nil
				}
			} else {
				return nil
			}
		} else {
			return nil
		}
		buffer.projection.PageStart = len(sorted.Pages)
	}
	order := make([]int, buffer.rows)
	filter := buffer.columns[0].values
	for i := range order {
		order[i] = i
	}
	if !buffer.insertion {
		slices.SortFunc(order, func(a, b int) int {
			left, right := filter[a], filter[b]
			if left.valid != right.valid {
				if left.valid {
					return 1
				}
				return -1
			}
			return cmp.Compare(int64(left.value.LowBits()), int64(right.value.LowBits()))
		})
	}
	projection := buffer.projection
	schema := buffer.schema()
	scope := snapshotOf(ctx)
	width := "narrow"
	if buffer.insertion {
		width = "scan"
	} else if len(buffer.columns) > arrowManagedSegmentColumns {
		width = "wide"
	}
	for start := 0; start < len(order); start += buffer.pageRows {
		if err := cancelled(ctx); err != nil {
			return err
		}
		index := projection.PageStart + len(projection.Pages)
		page := order[start:min(start+buffer.pageRows, len(order))]
		payload, bounds, err := buffer.encodePage(schema, page)
		if err != nil {
			return err
		}
		if len(payload) > arrowManagedSegmentBytes {
			return errorf(adbc.StatusInvalidData, "Arrow projection page exceeds the byte limit")
		}
		args := append(snapshotPutArrowSegment.Args(4), snapshotCatalogKey, snapshotMetadataGraph, arrowSegmentRegistry(projection.Data),
			arrowSegmentKey(meta.prefix(), index), scope.id, scope.pin.token, projection.Data, index, payload, width)
		n, err := once(ctx, s.redis(ctx), args...).Int()
		if err != nil {
			// The fixed function checks these grants before touching the
			// page or registry. Only skip an implicit projection on the
			// first definite refusal, before any pages were accepted.
			if buffer.automatic && len(projection.Pages) == 0 && ctx.Err() == nil &&
				strings.HasPrefix(err.Error(), "NOPERM Arrow snapshot segment requires ") {
				return nil
			}
			return wrapRedis(err, "sealing native Arrow segment")
		}
		if n != len(page) {
			return errorf(adbc.StatusInvalidData, "native Arrow segment row count mismatch")
		}
		// Insertion pages are never range-pruned or reduced. Their per-field
		// bounds would only enlarge every snapshot descriptor/read.
		if buffer.insertion {
			bounds = arrowSegmentBounds{Rows: len(page)}
		}
		bounds.IPCBytes = len(payload)
		projection.Pages = append(projection.Pages, bounds)
	}
	if !buffer.insertion {
		if err := buffer.collectCostStats(ctx); err != nil {
			return err
		}
	}
	if sorted != nil {
		sorted.Scan = projection
		meta.SnapshotArrow = sorted
	} else {
		meta.SnapshotArrow = projection
	}
	return nil
}

func (p *arrowProjectionBuffer) schema() *arrow.Schema {
	fields := make([]arrow.Field, 0, len(p.columns))
	for _, col := range p.columns {
		var typ arrow.DataType = arrow.PrimitiveTypes.Int64
		ct := col.meta.Type
		switch ct.Kind {
		case KindDecimal:
			typ = &arrow.Decimal128Type{Precision: ct.Precision, Scale: ct.Scale}
		case KindTimestamp:
			typ = &arrow.TimestampType{Unit: ct.Unit, TimeZone: ct.TZ}
		case KindString:
			typ = &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int32, ValueType: arrow.BinaryTypes.String}
		}
		fields = append(fields, arrow.Field{Name: col.meta.field(), Type: typ, Nullable: true})
	}
	return arrow.NewSchema(fields, nil)
}

func (p *arrowProjectionBuffer) encodePage(schema *arrow.Schema, order []int) ([]byte, arrowSegmentBounds, error) {
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	bounds := arrowSegmentBounds{Rows: len(order), IntegerBounds: make(map[string]arrowSegmentIntegerBounds)}
	for i, column := range p.columns {
		b := builder.Field(i)
		b.Reserve(len(order))
		switch b := b.(type) {
		case *array.Int64Builder:
			var numeric arrowSegmentIntegerBounds
			var seen bool
			for _, row := range order {
				cell := column.values[row]
				if !cell.valid {
					b.AppendNull()
					continue
				}
				n := int64(cell.value.LowBits())
				b.Append(n)
				if !seen {
					numeric.Min, numeric.Max, seen = n, n, true
				} else {
					numeric.Min, numeric.Max = min(numeric.Min, n), max(numeric.Max, n)
				}
			}
			if i == 0 {
				bounds.Min, bounds.Max, bounds.HasFilter = numeric.Min, numeric.Max, seen
			} else if seen {
				bounds.IntegerBounds[column.meta.field()] = numeric
			}
		case *array.TimestampBuilder:
			for _, row := range order {
				cell := column.values[row]
				if cell.valid {
					b.Append(arrow.Timestamp(int64(cell.value.LowBits())))
				} else {
					b.AppendNull()
				}
			}
		case *array.BinaryDictionaryBuilder:
			for _, row := range order {
				cell := column.values[row]
				if !cell.valid {
					b.AppendNull()
				} else if err := b.AppendString(column.strings[cell.value.LowBits()]); err != nil {
					return nil, bounds, err
				}
			}
		case *array.Decimal128Builder:
			for _, row := range order {
				cell := column.values[row]
				if cell.valid {
					b.Append(cell.value)
				} else {
					b.AppendNull()
				}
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
	if conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl); conn != nil && !conn.store.arrowFeatureAvailable(arrowFeatureSegments) {
		return false
	}
	return arrowReadOptimizationEnabled("REDIS_ARROW_MANAGED_SEGMENTS") && arrowReadDefaultsAllowed(ctx)
}

func arrowReadDefaultsAllowed(ctx context.Context) bool {
	return ctx.Value(arrowReadDefaultsKey{}) != nil || ctx.Value(arrowComputeKey{}) != nil
}

// A snapshot reader can hold the older HASH grants without permission
// to call the optional segment commands or read their physical keys.
func automaticSegmentDenied(ctx context.Context, err error) bool {
	return ctx.Value(arrowReadDefaultsKey{}) != nil &&
		(ctx.Value(arrowComputeKey{}) == nil || automaticArrowCompute(ctx)) && strings.HasPrefix(err.Error(), "NOPERM ")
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
	if arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_FIXED_AGGREGATE") && e.managedSegmentStarAvailable(ctx) &&
		e.advancedSegmentStarAvailable() {
		types := m.types()
		env := e.newEnv(ctx, types, params)
		if bound, ok := bindManagedSegmentFixed(plan, wp, aggs, env); ok {
			if arrowFixedIndexPreferred(m, wp, bound) {
				if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
					metrics.costIndexPreferred.Add(1)
				}
				return nil, false, nil
			}
			if groups, used, err := e.managedSegmentStar(ctx, m, bound, []arrowStarLookup{}, nil, aggs, types, env, 1); used || err != nil {
				return groups, used, err
			}
		}
	}
	if p.Value == "" {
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

func (p *arrowSegmentProjection) allPages(expected int64) ([]int, error) {
	return p.selectPages(expected, func(arrowSegmentBounds) bool { return true })
}

func (p *arrowSegmentProjection) overlappingPages(expected, lo, hi int64) ([]int, error) {
	return p.selectPages(expected, func(page arrowSegmentBounds) bool {
		return page.HasFilter && page.Min <= hi && page.Max >= lo
	})
}

func (p *arrowSegmentProjection) selectPages(expected int64, keep func(arrowSegmentBounds) bool) ([]int, error) {
	if len(p.Pages) == 0 || len(p.Pages) > arrowManagedSegmentPages {
		return nil, errorf(adbc.StatusInvalidData, "invalid managed Arrow projection manifest")
	}
	var rows int64
	selected := make([]int, 0, len(p.Pages))
	for i, page := range p.Pages {
		if page.Rows < 1 || page.Rows > arrowManagedSegmentRows || page.HasFilter && page.Min > page.Max {
			return nil, errorf(adbc.StatusInvalidData, "invalid managed Arrow segment bounds")
		}
		for field, bounds := range page.IntegerBounds {
			scale, found := p.columnScale(field)
			if !found || scale != 0 || field == p.Filter || bounds.Min > bounds.Max {
				return nil, errorf(adbc.StatusInvalidData, "invalid managed Arrow segment column bounds")
			}
		}
		rows += int64(page.Rows)
		if keep(page) {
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
