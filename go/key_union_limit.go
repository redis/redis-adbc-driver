// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Long key unions on RAM (#677). A pushed union holds at most maxUnionTerms
// values, and a longer IN list was read whole, each row probing the list's
// hash set (inlist.go). On a column with a TAG key mirror (keyTagIndexed) a
// union of keys is one TAG term per key (keyTagUnionQuery), which Search
// answers far faster than NUMERIC points, so on RAM such a union may hold
// more keys while it costs less than the scan it replaces. NUMERIC unions,
// unmirrored columns, Flex and the streamed join demands (which have their
// own limits, demandTermLimit) keep maxUnionTerms.

// keyTagUnionTermsMax bounds a long mirrored union (keyUnionLimit). Search's
// cost per TAG term grows with the union (on Redis Software RAM with 4x QPF
// a raw union of 800,000 indexed rows cost 1.3-1.8 us per key up to 20,000
// keys, then 3.0 at 50,000 and 5.5 us at 131,072), and the partitioned reads
// evaluate it again in each 65,536-row partition (parallel aggregates and
// top-k, aggregatePartitionRows), so their cost grows with its square. On
// 1,000,000 rows the slowest measured shape, a partitioned ORDER BY ... LIMIT
// 10, took 1.1 s at 16,384 keys, 3.5 s at 32,768 and 11.5 s at 65,536, slower
// than reading the table without the union (5.4 s). Within this bound a
// union of unique keys also fits a complete candidate read
// (snapshotUnionCandidateCap).
const keyTagUnionTermsMax = 1 << 14

// keyTagUnionRowsPerTerm is the row images a long mirrored union's key must
// spare. A scan read a row image in 6-8 us; a union fetched a key's row in
// 17 us (12,500 keys of 100,000 rows) to 27 us (16,384 of 1,000,000), and
// the prototype's unions broke even with the scan at about 2 (100,000 rows)
// to 8 (1,000,000 rows) row images per key. At 8 a union at its limit costs
// about a quarter of the scan: 12,500 keys of 100,000 rows took 0.22 s
// against 0.76 s.
const keyTagUnionRowsPerTerm = 8

// keyTagUnionLimit is the most keys a mirrored union on a table of rows row
// images (snapshotRowImages) may hold: rows/keyTagUnionRowsPerTerm, within
// maxUnionTerms and keyTagUnionTermsMax.
func keyTagUnionLimit(rows int64) int {
	return int(min(int64(keyTagUnionTermsMax), max(int64(maxUnionTerms), rows/keyTagUnionRowsPerTerm)))
}

// snapshotRowImages is the row images of meta's segments, as its metadata
// records them: what a scan of the table reads. Unknown counts are zero.
func snapshotRowImages(meta *tableMeta) int64 {
	var rows int64
	for _, seg := range meta.snapshotSegments() {
		rows += max(0, seg.Rows)
	}
	return rows
}

// keyUnionLimit is the most values a pushed union on cm, a column of meta,
// may hold: maxUnionTerms, or on RAM for a column with a published TAG key
// mirror (keyTagIndexed) keyTagUnionLimit of the table's row images.
// Errors reading the mirror are returned, never read as its absence.
func (e *executor) keyUnionLimit(ctx context.Context, meta *tableMeta, cm columnMeta) (int, error) {
	if e.store == nil || e.store.flexEnabled() {
		return maxUnionTerms, nil
	}
	limit := keyTagUnionLimit(snapshotRowImages(meta))
	if limit <= maxUnionTerms {
		return maxUnionTerms, nil
	}
	if _, tagged, err := e.keyTagMirror(ctx, meta, cm); err != nil || !tagged {
		return maxUnionTerms, err
	}
	return limit, nil
}

// longKeyUnionQuery is keyUnionQuery for a union of more than maxUnionTerms
// values on cm, a column of meta: only a union on cm's TAG key mirror of at
// most keyUnionLimit values whose candidates a complete read takes
// (longUnionFits) is pushed. Runs of consecutive keys in it are NUMERIC
// ranges only while there are at most maxUnionTerms of them (the NUMERIC
// union's limit), else TAG terms (keyUnionQuery). ok is false otherwise: the
// predicate is then read whole, as before.
func (e *executor) longKeyUnionQuery(ctx context.Context, meta *tableMeta, cm columnMeta, values []Value) (string, bool, error) {
	if len(values) > keyTagUnionTermsMax {
		return "", false, nil
	}
	limit, err := e.keyUnionLimit(ctx, meta, cm)
	if err != nil || len(values) > limit {
		return "", false, err
	}
	q, ok, mirrored, err := e.keyUnionQuery(ctx, meta, cm, values)
	if err != nil || !ok || !mirrored {
		return "", false, err
	}
	if ok, err := e.longUnionFits(ctx, meta, q); err != nil || !ok {
		return "", false, err
	}
	return q, true, nil
}

// longUnionFits reports whether a complete candidate read
// (snapshotCandidateScan.readCompleteUnion) takes every candidate of q, a
// long union on meta, in each of meta's published segments: one count of
// each segment that holds more row images than such a read takes. Row-ID
// windows would otherwise each evaluate the whole union again: 65,536
// customer keys (262,144 of 1,000,000 rows) ran for more than ten minutes
// that way, against 6.2 s reading the table without the union. On 1,000,000
// rows the count cost 5-12% of the statement (30 ms at 16,384 keys). A
// partial-result warning reads as not fitting; errors are returned.
func (e *executor) longUnionFits(ctx context.Context, meta *tableMeta, q string) (bool, error) {
	if unionAlternatives(q) < snapshotUnionCompleteTerms {
		return true, nil // read in row-ID windows, whose union is cheap
	}
	cap := e.store.paginationCaps(ctx, snapshotSourceIndex(ctx, meta))[0]
	for _, seg := range meta.snapshotSegments() {
		if snapshotOwns(ctx, seg.Prefix) {
			continue // private rows are read from their directories
		}
		most := snapshotUnionReadRows(cap, seg.Prefix)
		if seg.Rows > 0 && seg.Rows <= most {
			continue
		}
		reply, err := e.store.searchDo(ctx, seg.Index, "FT.SEARCH", seg.Index, q, "NOCONTENT", "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2).Result()
		if err != nil {
			return false, wrapRedis(err, "failed to count long union candidates")
		}
		if snapshotReplyWarning(reply) {
			return false, nil
		}
		total, err := parseSearchCount(reply)
		if err != nil {
			return false, err
		}
		if total > most {
			return false, nil
		}
	}
	return true, nil
}
