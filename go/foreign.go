// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/google/uuid"
)

const foreignSchema = "redis_foreign"

func virtualReadOnly(schema string) error {
	return errorf(adbc.StatusInvalidArgument, "schema %q is read-only", schema)
}

func parseForeignIndexes(value string) (bool, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errorf(adbc.StatusInvalidArgument, "%s must be true or false", OptionStringForeignIndexes)
}

// Discovery writes no metadata and uses a bounded index sample, never SCAN.
// Names match search indexes exactly; quote punctuation in SQL identifiers.
func (s *store) foreignNames(ctx context.Context) ([]string, error) {
	if !s.foreignIndexes {
		return nil, nil
	}
	h := &hashConn{st: s, client: s.redis(ctx)}
	indexes, _, err := h.searchIndexes(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, ix := range indexes {
		if ix.keyType != "HASH" || driverIndexName(ix.name) {
			continue
		}
		owned, err := s.redis(ctx).SIsMember(ctx, indexesKey, ix.name).Result()
		if err != nil {
			return nil, wrapRedis(err, "failed to check index ownership")
		}
		if !owned {
			names = append(names, ix.name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// flexProbePrefix starts every Flex detection index name (flexProbeName).
const flexProbePrefix = "adbc:flex-probe:"

// driverIndexName reports whether a Search index name is one the driver
// creates for itself: snapshot data, live tables, or another connection's
// short-lived Flex detection probe (#812). None is an application index.
func driverIndexName(name string) bool {
	if snapshotDataID(name) != "" || strings.HasPrefix(name, liveIndexPrefix) {
		return true
	}
	id, ok := strings.CutPrefix(name, flexProbePrefix)
	if !ok {
		return false
	}
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

// errNoForeignIndex means a name is not an application HASH index: it is a
// driver index or not a HASH index, or a direct native reply said that the
// index does not exist. Any other failure leaves the question open.
var errNoForeignIndex = errors.New("no application HASH index")

// indexMissing accepts only a direct native unknown-index reply. A wrapped
// or joined error can also carry a lost reply, so it never decides.
func indexMissing(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	return ok && isUnknownIndex(native)
}

func (s *store) foreignTable(ctx context.Context, name string) (*tableMeta, error) {
	if !s.foreignIndexes {
		return nil, tableNotFound(foreignSchema, name)
	}
	m, _, err := s.inspectForeign(ctx, name)
	if errors.Is(err, errNoForeignIndex) {
		return nil, tableNotFound(foreignSchema, name)
	}
	return m, err
}

// inspectForeign infers a foreign table from an application HASH index and
// returns the index definition it read, with one FT.INFO. It returns
// errNoForeignIndex when there is no such application index, including one
// dropped since it was listed.
func (s *store) inspectForeign(ctx context.Context, name string) (*tableMeta, indexInfo, error) {
	if driverIndexName(name) {
		return nil, indexInfo{}, errNoForeignIndex
	}
	owned, err := s.redis(ctx).SIsMember(ctx, indexesKey, name).Result()
	if err != nil {
		return nil, indexInfo{}, wrapRedis(err, "failed to check index ownership")
	}
	if owned {
		return nil, indexInfo{}, errNoForeignIndex
	}
	raw, err := s.searchDo(ctx, name, "FT.INFO", name).Result()
	if err != nil {
		if indexMissing(err) {
			return nil, indexInfo{}, errNoForeignIndex
		}
		return nil, indexInfo{}, wrapRedis(err, "failed to inspect foreign index")
	}
	info := indexInfoOf(raw)
	if info.keyType != "HASH" {
		return nil, indexInfo{}, errNoForeignIndex
	}
	// Search document IDs preserve binary key identity. Redis 8.6 can return
	// NULL attributes for an aggregate LOAD @__key when that key contains NUL.
	// Keep discovery bounded and fetch authoritative HASH fields separately.
	sample, err := s.searchDo(ctx, name, "FT.SEARCH", name, "*", "NOCONTENT", "LIMIT", 0, 128, "TIMEOUT", 0, "DIALECT", 2).Result()
	if err != nil {
		if indexMissing(err) {
			return nil, indexInfo{}, errNoForeignIndex
		}
		return nil, indexInfo{}, wrapRedis(err, "failed to sample foreign index keys")
	}
	if snapshotReplyWarning(sample) {
		return nil, indexInfo{}, errorf(adbc.StatusIO, "foreign index sample returned a partial-result warning")
	}
	keys, err := parseSearchKeys(sample)
	if err != nil {
		return nil, indexInfo{}, err
	}
	fetched, err := s.fetchKeyRows(ctx, keys, nil)
	if err != nil {
		return nil, indexInfo{}, err
	}
	var hashes []hashRow
	for _, r := range fetched {
		row := hashRow{key: r["__key"]}
		for field := range r {
			if field != "__key" {
				row.fields = append(row.fields, field)
			}
		}
		sort.Strings(row.fields)
		for _, field := range row.fields {
			row.values = append(row.values, r[field])
		}
		hashes = append(hashes, row)
	}
	cols, _, err := guessTable(hashes, guessOptions{})
	if err != nil {
		return nil, indexInfo{}, err
	}
	m := &tableMeta{Schema: foreignSchema, Name: name, IndexName: name, Foreign: true, Adopted: true, KeyRows: true, AppIndex: true, readAt: time.Now()}
	if len(info.prefixes) > 0 {
		m.KeyPrefix = info.prefixes[0]
	}
	seen := map[string]bool{}
	for _, c := range cols {
		cm := columnMeta{Name: c.name, Type: c.inPlace, Nullable: true, Encoding: c.encoding}
		if cm.Encoding == "text" {
			cm.TextFormat = c.guess.format
		}
		m.Columns = append(m.Columns, cm)
		seen[c.fieldOrName()] = true
	}
	for _, a := range info.attrs {
		if seen[a.identifier] || a.identifier == "" || isSystemColumn(a.identifier) {
			continue
		}
		t := typeString
		if a.typ == "NUMERIC" {
			t = typeFloat64
		}
		m.Columns = append(m.Columns, columnMeta{Name: a.identifier, Type: t, Nullable: true})
		seen[a.identifier] = true
	}
	sort.Slice(m.Columns, func(i, j int) bool { return m.Columns[i].Name < m.Columns[j].Name })
	applyAppAttrs(m, info.attrs)
	return m, info, nil
}
