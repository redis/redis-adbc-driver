// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// With Flex, a streamed join's key demand on an integer fact column that has
// a TAG key mirror (keyTagAttr) is written as one union of TAG terms
// (keyTagUnionQuery) and may hold more keys than a NUMERIC union. On the
// TPC-H SF1 Flex shard (Redis Software 8.8.0, Search on disk, 4x QPF) a
// NUMERIC point term on lineitem's l_orderkey cost about 2.4 ms on the
// compacted published index and 13-30 ms on a freshly loaded one, while a
// TAG term cost 34-47 us. Q10's 57,069-order demand then selects its
// lineitem candidates in seconds; as NUMERIC terms it exceeded
// flexDemandTermsMax and lineitem was read whole.

// flexKeyTagTermsMax bounds a key demand on a mirrored column. Its query is
// read as batches of flexTagUnionBatchTerms keys (flexUnionBatches), at about
// 40 us of Search per key, so the largest demand costs about 10 s of Search
// spread over flexUnionWorkers.
const flexKeyTagTermsMax = 1 << 18

// flexKeyTagRowsPerTerm is the fact rows a mirrored demand term must spare:
// a TAG term costs about as much as reading a few fact rows.
const flexKeyTagRowsPerTerm = 8

// keyTagRunMin is the average run of consecutive keys at which a mirrored
// demand is written as NUMERIC ranges instead (integerRunUnionQuery). A range
// term costs about as much as 60 TAG terms on the compacted index, so from
// here the two forms cost within a small factor of each other (SSB's 1993
// dates: 12 monthly ranges, about 30 ms, or 365 TAG terms, about 15 ms), and
// such demands keep the range form their plans were measured with.
const keyTagRunMin = 16

// flexKeyTagDemandLimit is flexFactDemandLimit for a fact column with a TAG
// key mirror: up to flexKeyTagTermsMax and factRows/flexKeyTagRowsPerTerm
// terms, while the demand's expected candidates, the fact's rows per
// dimension row (rounded up) for each term, fit the fact's shared candidate
// budget (flexSharedFor). It is never below flexDemandTerms.
func flexKeyTagDemandLimit(fact *tableMeta, factRows, dimRows int64) int {
	if factRows <= 0 || dimRows <= 0 {
		return flexDemandTerms
	}
	fanout := factRows/dimRows + min(1, factRows%dimRows)
	limit := min(int64(flexKeyTagTermsMax), factRows/flexKeyTagRowsPerTerm, flexSharedFor(fact).rows/fanout)
	return int(max(int64(flexDemandTerms), limit))
}

// keyTagCache remembers the TAG key mirrors of each index it has read. The
// mirrors of an index never change: published snapshot layouts are immutable
// (ALTER and compaction create new indexes), an index name is never reused,
// and the FT.ALTER that RAM uses to add an attribute never adds a mirror
// (indexAttrArgs). Flex has no FT.ALTER.
type keyTagCache struct {
	mu      sync.Mutex
	indexes map[string]map[string]bool // index name -> mirror attribute names
}

// keyTagCacheMax bounds keyTagCache; when full it starts again.
const keyTagCacheMax = 4096

// keyTagIndexed returns cm's TAG key mirror attribute when m is a managed
// snapshot table, on Flex or RAM, whose every published index (each
// segment's and m's own) has it, as FT.INFO reports: a TAG attribute named
// keyTagAttr(cm) on cm's own HASH field. An index created before the mirror
// existed, or a column keyTagAttr does not mirror, keeps the NUMERIC union.
// Errors are returned as they are, never read as a missing mirror.
func (s *store) keyTagIndexed(ctx context.Context, m *tableMeta, cm columnMeta) (string, bool, error) {
	attr, ok := keyTagAttr(cm)
	if !ok || m == nil || !managedRowIDTable(m) || m.Live || m.Unmanaged || len(m.PendingCleanup) != 0 {
		return "", false, nil
	}
	// Only published indexes decide. A segment this statement owns is private
	// output whose index is created only when it is sealed: Search never reads
	// it before then (staging reads its exact directory, and an empty private
	// tail is skipped), and FT.INFO would refuse it. snapshotSegments ends with
	// m's own prefix and index.
	var indexes []string
	for _, seg := range m.snapshotSegments() {
		if !snapshotOwns(ctx, seg.Prefix) {
			indexes = append(indexes, seg.Index)
		}
	}
	if len(indexes) == 0 {
		return "", false, nil
	}
	slices.Sort(indexes)
	for _, index := range slices.Compact(indexes) {
		if index == "" {
			return "", false, nil
		}
		attrs, err := s.keyTagAttrs(ctx, index)
		if err != nil {
			return "", false, err
		}
		if !attrs[attr] {
			return "", false, nil
		}
	}
	return attr, true, nil
}

// keyTagAttrs is the set of TAG key mirror attributes of index.
func (s *store) keyTagAttrs(ctx context.Context, index string) (map[string]bool, error) {
	phase, _ := ctx.Value(joinLookupKeyTagPhaseKey{}).(*joinSearchCandidatePhases)
	c := &s.keyTags
	c.mu.Lock()
	attrs, ok := c.indexes[index]
	c.mu.Unlock()
	if ok {
		if phase != nil {
			phase.keyTagHits.Add(1)
		}
		return attrs, nil
	}
	start := queryStartupClock(phase != nil)
	reply, err := s.searchDo(ctx, index, "FT.INFO", index).Result()
	if phase != nil {
		phase.keyTagInfoCalls.Add(1)
		phase.keyTagInfoNanos.Add(time.Since(start).Nanoseconds())
	}
	if err != nil {
		return nil, wrapRedis(err, "failed to read the search index attributes")
	}
	if fields, ok := redisReplyFields(reply); !ok || snapshotReplyWarning(fields) {
		return nil, errorf(adbc.StatusIO, "invalid search index attributes")
	}
	attrs = keyTagAttrsOf(indexInfoOf(reply))
	c.mu.Lock()
	if c.indexes == nil || len(c.indexes) >= keyTagCacheMax {
		c.indexes = map[string]map[string]bool{}
	}
	c.indexes[index] = attrs
	c.mu.Unlock()
	return attrs, nil
}

// keyTagAttrsOf is the set of TAG key mirror attributes in info: TAG
// attributes named keyTagPrefix plus their own HASH field.
func keyTagAttrsOf(info indexInfo) map[string]bool {
	attrs := map[string]bool{}
	for _, a := range info.attrs {
		field, ok := strings.CutPrefix(a.name, keyTagPrefix)
		if ok && field != "" && a.identifier == field && strings.EqualFold(a.typ, "TAG") {
			attrs[a.name] = true
		}
	}
	return attrs
}

// keyTagDemand is a key demand's column with a TAG key mirror (unionTerm).
type keyTagDemand struct {
	col, attr string
	// numeric: the demand also fits the NUMERIC union limit, so a demand
	// keyTagUnionQuery cannot write may still be a NUMERIC union.
	numeric bool
}

// demandColumn is the column of leaves when each is `column = literal` on
// the same column (keyDemandExpr's OR), or "".
func demandColumn(leaves []Expr) string {
	name := ""
	for _, leaf := range leaves {
		b, ok := leaf.(*Binary)
		if !ok || b.Op != "=" {
			return ""
		}
		ref, ok := b.L.(*ColumnRef)
		if _, lit := b.R.(*Literal); !ok || !lit || ref.Outer != 0 || name != "" && ref.Name != name {
			return ""
		}
		name = ref.Name
	}
	return name
}

// keyTagUnionQuery is a union of cm's values on its TAG key mirror attr:
// `@attr:{k1|k2|…}`, each key in the exact decimal text encodeStored writes
// (a negative key's minus escaped), sorted and without duplicates. NULLs
// match no row and are left out. A value of another type than cm's, or no
// key at all, is refused. Keys whose runs of consecutive keys average
// keyTagRunMin or more are written as NUMERIC ranges (integerRunUnionQuery)
// when every key is within ±2^53 (exactDoubleLimit), where a range's bounds
// are exact, and there are at most flexDemandTerms runs; other keys keep TAG
// terms, whose decimal text is exact for every key. A column with missing
// values is widened as the NUMERIC union is.
func keyTagUnionQuery(cm columnMeta, attr string, values []Value, z tzZone) (string, bool) {
	return keyTagUnionQueryRuns(cm, attr, values, z, flexDemandTerms)
}

// keyTagUnionQueryRuns is keyTagUnionQuery with at most maxRuns NUMERIC
// ranges.
func keyTagUnionQueryRuns(cm columnMeta, attr string, values []Value, z tzZone, maxRuns int) (string, bool) {
	if !cm.Type.Kind.isInteger() || !simpleName(attr) {
		return "", false
	}
	keys := make([]int64, 0, len(values))
	for _, v := range values {
		if v.Null {
			continue
		}
		if v.T != cm.Type {
			return "", false
		}
		keys = append(keys, v.I)
	}
	if len(keys) == 0 {
		return "", false
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	runs := 1
	for i := 1; i < len(keys); i++ {
		if keys[i] != keys[i-1]+1 {
			runs++
		}
	}
	if len(keys) >= keyTagRunMin*runs && runs <= maxRuns && keys[0] >= -exactDoubleLimit && keys[len(keys)-1] <= exactDoubleLimit {
		return integerRunUnionQuery(cm, values, z)
	}
	var b strings.Builder
	b.Grow(len(attr) + 4 + 9*len(keys))
	b.WriteString("@" + attr + ":{")
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(escapeTag(strconv.FormatInt(k, 10)))
	}
	b.WriteByte('}')
	q, _ := widenMissing(b.String(), cm, equalsAny(values, z))
	return q, true
}

// keyUnionQuery is unionQuery for a union of keys on cm, a column of meta
// (#677). An integer column with a TAG key mirror (keyTagIndexed) is matched
// on the mirror instead (keyTagUnionQuery): a NUMERIC point term reads a
// whole range of entries, on a Flex disk index about 2 ms on SF1 lineitem
// against about 40 us for a TAG term, and on RAM (3 shards, 1M rows) a
// 1,000-key union took 33 ms against 2.3 ms. The values are first
// converted to cm's type as unionQuery converts them; one that cannot equal
// a stored value is left out, and a union of only such values or NULLs
// matches nothing. mirrored reports the mirror's union, which is exact for
// every key, also outside ±2^53 (exactDoubleLimit), and holds at most
// maxUnionTerms NUMERIC ranges (keyTagUnionQueryRuns), also for a long
// union (longKeyUnionQuery). Any other union is unionQuery's. Callers still
// re-check the predicate on the rows. Errors reading the mirror are
// returned, never read as its absence.
func (e *executor) keyUnionQuery(ctx context.Context, meta *tableMeta, cm columnMeta, values []Value) (q string, ok, mirrored bool, err error) {
	z := e.zone()
	attr, tagged, err := e.keyTagMirror(ctx, meta, cm)
	if err != nil {
		return "", false, false, err
	}
	if !tagged {
		q, ok = unionQuery(cm, values, z)
		return q, ok, false, nil
	}
	keys := make([]Value, 0, len(values))
	for _, v := range values {
		if v.Null {
			continue
		}
		cv, err := coerceIn(v, cm.Type, z)
		if err != nil || cv.Null {
			continue // cannot equal any stored value
		}
		keys = append(keys, cv)
	}
	if len(keys) == 0 {
		return noMatchQuery, true, true, nil
	}
	if q, ok = keyTagUnionQueryRuns(cm, attr, keys, z, maxUnionTerms); !ok {
		q, ok = unionQuery(cm, values, z)
		return q, ok, false, nil
	}
	return q, true, true, nil
}

// keyTagMirror is keyTagIndexed for an integer column cm of meta.
func (e *executor) keyTagMirror(ctx context.Context, meta *tableMeta, cm columnMeta) (string, bool, error) {
	if e.store == nil || !cm.Type.Kind.isInteger() {
		return "", false, nil
	}
	return e.store.keyTagIndexed(ctx, meta, cm)
}

// keyTagDemandLimits is dim's keyTagLimits for fact (view and base) with
// factRows rows and dimRows dimension rows: flexKeyTagDemandLimit for each
// fact column that has a TAG key mirror, else 0.
func (e *executor) keyTagDemandLimits(ctx context.Context, view, base *tableMeta, dim *starDimension, factRows, dimRows int64) ([]int, error) {
	var limits []int
	for pair, name := range dim.factCols {
		cm, ok := view.column(name)
		if !ok {
			continue
		}
		_, tagged, err := e.store.keyTagIndexed(ctx, view, cm)
		if err != nil {
			return nil, err
		}
		if tagged {
			if limits == nil {
				limits = make([]int, len(dim.factCols))
			}
			limits[pair] = flexKeyTagDemandLimit(base, factRows, dimRows)
		}
	}
	return limits, nil
}
