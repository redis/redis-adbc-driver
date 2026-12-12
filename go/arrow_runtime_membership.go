// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/base64"
	"slices"
)

const arrowBitmapMaxBits = 256 * 1024
const arrowBitmapMaxKeys = 64 * 1024

// The caller supplies distinct keys from a prepared dimension. An integer
// range is exact only when the set covers every key between its bounds.
func arrowRuntimeIntegerMembership(keys []int64, bitmap bool) arrowHashFilter {
	if len(keys) == 0 {
		return arrowHashFilter{}
	}
	lo, hi := keys[0], keys[0]
	for _, key := range keys[1:] {
		lo, hi = min(lo, key), max(hi, key)
	}
	width := uint64(hi) - uint64(lo)
	if width == uint64(len(keys)-1) {
		return arrowHashFilter{Op: "range", Min: &lo, Max: &hi}
	}
	if bitmap && width < arrowBitmapMaxBits {
		n := int(width/8) + 1
		// Allow for the bitmap's extra JSON fields. Each list entry costs
		// at least four bytes including its brackets and separator.
		if len(keys) > arrowFilterKeys || base64.StdEncoding.EncodedLen(n)+48 < 4*len(keys)-1 {
			bits := make([]byte, n)
			for _, key := range keys {
				bit := uint64(key) - uint64(lo)
				bits[bit/8] |= 1 << (bit % 8)
			}
			return arrowHashFilter{Op: "member_bitmap", Base: &lo, Bits: bits}
		}
	}
	if len(keys) > arrowFilterKeys {
		return arrowHashFilter{}
	}
	slices.Sort(keys)
	list := make([][]int64, len(keys))
	for i := range keys {
		list[i] = keys[i : i+1 : i+1]
	}
	return arrowHashFilter{Op: "member", Keys: list}
}

// Prune only page ranges that cannot intersect an exact inner join key set.
// For a compound equality, each component is independently necessary. The
// module still probes the full tuple to enforce correlation and multiplicity.
func pruneSegmentJoinPages(p *arrowSegmentProjection, fields []string, lookups []arrowStarLookup,
	pages []int, dateReduction *segmentDateReduction) []int {
	if len(pages) == 0 {
		return pages
	}
	for i, lookup := range lookups {
		if lookup.Left || dateReduction != nil && i != dateReduction.Lookup {
			continue
		}
		field := fields[lookup.Key]
		if lookup.Matches == nil {
			if segmentJoinFieldHasBounds(p, field, pages) {
				keys := make([]int64, 0, len(lookup.Rows))
				for key := range lookup.Rows {
					keys = append(keys, key)
				}
				pages = pruneSegmentFieldPages(p, field, keys, pages)
			}
		} else {
			for component, slot := range []*int{&lookup.Key, lookup.SecondKey} {
				if slot == nil || component == 1 && dateReduction != nil {
					break
				}
				field := fields[*slot]
				if !segmentJoinFieldHasBounds(p, field, pages) {
					continue
				}
				keys := make([]int64, len(*lookup.Matches))
				for j, match := range *lookup.Matches {
					keys[j] = match.Key[component]
				}
				pages = pruneSegmentFieldPages(p, field, keys, pages)
			}
		}
		if len(pages) == 0 {
			break
		}
	}
	return pages
}

// Old projections record bounds only for the primary filter. Avoid copying
// and sorting lookup keys when the selected pages have no useful bounds.
func segmentJoinFieldHasBounds(p *arrowSegmentProjection, field string, pages []int) bool {
	return len(pages) != 0 && (field == p.Filter || slices.ContainsFunc(pages, func(page int) bool {
		_, ok := p.Pages[page].IntegerBounds[field]
		return ok
	}))
}

func pruneSegmentFieldPages(p *arrowSegmentProjection, field string, keys []int64, pages []int) []int {
	if len(keys) == 0 {
		return pages
	}
	if len(pages) == 1 {
		// A single page can use the immutable lookup keys as an unsorted
		// set, saving the sort when most of the table is already excluded.
		page := p.Pages[pages[0]]
		bounds, known := segmentJoinFieldBounds(p, field, page)
		if known && !slices.ContainsFunc(keys, func(key int64) bool {
			return key >= bounds.Min && key <= bounds.Max
		}) {
			return pages[:0]
		}
		return pages
	}
	slices.Sort(keys)
	return slices.DeleteFunc(pages, func(i int) bool {
		bounds, known := segmentJoinFieldBounds(p, field, p.Pages[i])
		return known && !keyRangeOverlaps(keys, bounds.Min, bounds.Max)
	})
}

func segmentJoinFieldBounds(p *arrowSegmentProjection, field string, page arrowSegmentBounds) (arrowSegmentIntegerBounds, bool) {
	if field == p.Filter {
		if !page.HasFilter {
			return arrowSegmentIntegerBounds{Min: 1, Max: 0}, true
		}
		return arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}, true
	}
	bounds, ok := page.IntegerBounds[field]
	return bounds, ok
}

func keyRangeOverlaps(sorted []int64, low, high int64) bool {
	i, _ := slices.BinarySearch(sorted, low)
	return i < len(sorted) && sorted[i] <= high
}
