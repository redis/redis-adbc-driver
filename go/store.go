// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

// Storage layout
//
// This is a hybrid index-row layout.
//
// Primary data store: every row is a flat HASH holding the complete row, one
// field per non-NULL column plus a hidden __rowid field (so rows whose columns
// are all NULL still exist). Full rows are always read from here (HMGET), never
// from the index:
//
//	<schema>:<table>:<rowid>        HASH   __rowid, col1, col2, ... colN
//
// A column added by ADD COLUMN … DEFAULT is the exception: rows that existed
// then read the default without a field (see "Missing values" in
// defaults.go). Values are stored as text (encodeStored); a float NaN is
// "infinity", which the index reads as +Infinity, because RediSearch
// doesn't index a HASH whose NUMERIC field is "NaN" (see nan.go).
//
// Secondary index: a RediSearch index over the row prefix that only covers the
// columns used for filtering, sorting and aggregation. Numeric-like columns
// are NUMERIC SORTABLE and strings are TAG SORTABLE UNF (which doesn't hold
// every string exactly, see tags.go); binary columns and columns declared
// NOINDEX are not indexed and just sit in the HASHes:
//
//	idx:<schema>:<table>            FT index ON HASH PREFIX 1 <schema>:<table>:
//
// Driver metadata lives under one hash tag ({meta}), so every metadata key
// is in the same hash slot and metadata transactions (MULTI/EXEC) also work
// on sharded databases. Row keys have no hash tag, so rows spread across
// shards:
//
//	adbc:{meta}:table:<schema>:<table>   STRING JSON column definitions
//	adbc:{meta}:seq:<schema>:<table>     STRING row id counter
//	adbc:{meta}:tables:<schema>          SET    table names
//	adbc:{meta}:schemas                  SET    schema names
//
// Temporary tables and views live in per-connection schemas (see temp.go).
//
// Schema and table names are percent-escaped in key names so that ':' in a
// name cannot make two tables share a key prefix, and '{' / '}' cannot form
// a hash tag.
//
// Key prefixes are never reused. A table that is created, truncated
// (truncateTables), or moved by a re-keying rename (rekey.go) takes the
// first <schema>:<table>: or <schema>:<table>~N: (and the index name
// idx:<schema>:<table>[~N]) that no table has ever had: a statement that
// read a dropped table's metadata may still be writing rows under its
// prefix, and rows left there must not become another table's.
// adbc:{meta}:names:next (HASH) holds the last N handed out for each name.
// See claimNames.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const (
	catalogName     = "redis"
	defaultSchema   = "public" // Legacy schema; existing data stays here.
	managedSchema   = "redis_managed"
	unmanagedSchema = "redis_unmanaged"
	rowIDField      = "__rowid"
	metaPrefix      = "adbc:{meta}:"
	schemasKey      = metaPrefix + "schemas"
	// keyField is the system column that holds a row's key in a table whose
	// rows are identified by their keys (tableMeta.KeyRows, keyrows.go).
	keyField = "__key"

	// maxIndexed caps the number of indexed (SORTABLE) attributes per table;
	// further columns are stored but not indexed.
	maxIndexed = 200
	// tagSeparator is the TAG separator for string columns. String values are
	// indexed whole, so a character that should never appear in data is used.
	tagSeparator = "\x1f"
	// pipelineChunk is the number of commands sent per pipeline round trip.
	pipelineChunk = 1000
	// wideFetchChunk amortizes wide discovery/fetch round trips. Narrow reads
	// retain pipelineChunk; a larger batch trades peak memory for elapsed time.
	wideFetchChunk = 4096
	// cursorCount is the FT.AGGREGATE cursor page size. Every page is a
	// round trip, so pages are large; pageValues caps the fields per page so
	// that pages of wide rows stay a bounded size.
	cursorCount = 10000
	pageValues  = 200_000
)

type columnMeta struct {
	PlainIndex bool      `json:"plain_index,omitempty"`
	Identity   string    `json:"identity,omitempty"`
	Sequence   TableName `json:"sequence,omitempty"`
	DefaultOID int64     `json:"default_oid,omitempty"`
	// Encoding is "text" for application-owned booleans and date/time text.
	// Such columns are read and compared in the driver, never as NUMERIC.
	Encoding   string  `json:"encoding,omitempty"`
	TextFormat string  `json:"text_format,omitempty"`
	Name       string  `json:"name"`
	Type       ColType `json:"type"`
	Nullable   bool    `json:"nullable"`
	// Indexed columns are part of the RediSearch index.
	Indexed bool `json:"indexed"`
	// Field is the HASH field / index attribute when it differs from Name:
	// after RENAME COLUMN (the data keeps its original field), and in join
	// views (which name columns alias.column).
	Field string `json:"field,omitempty"`
	// SearchAlias binds a quoted HASH field to an expression-safe Search
	// attribute. It is independent of the public SQL name and survives renames,
	// refreshes and private generation rebuilds. HASH reads still use field().
	SearchAlias string `json:"search_alias,omitempty"`
	// Default is the SQL text of the column's DEFAULT expression, evaluated
	// for inserted rows that give the column no value.
	Default string `json:"default,omitempty"`
	// Missing is the value, encoded as in the HASHes, of a column added by
	// ADD COLUMN … DEFAULT for the rows that existed then: rows with __rowid
	// up to MissingThrough that have no field for it (see "Missing values"
	// in defaults.go). MissingThrough is 0 when there were none.
	Missing        string `json:"missing,omitempty"`
	MissingThrough int64  `json:"missing_through,omitempty"`
	// TagValues is how exactly the index holds the values of an indexed
	// string column: "" (all as they are), tagsNormalized or tagsTruncated
	// (see tags.go). TagsChecked says it covers every stored value; columns
	// of tables created before it was recorded are checked once.
	TagValues   string `json:"tag_values,omitempty"`
	TagsChecked bool   `json:"tags_checked,omitempty"`
	// NaNs says an indexed float column may hold a NaN, which the index
	// holds as +Infinity (see nan.go). It is set before one is written and
	// never cleared.
	NaNs bool `json:"nans,omitempty"`
	// Comment is the column's COMMENT ON text (see comment.go).
	Comment string `json:"comment,omitempty"`
	// App is what the attribute of the application's index on the column's
	// field can do, in a table with AppIndex (set for each statement, see
	// appindex.go).
	App *appAttr `json:"-"`
	// label is the name a result column takes from the column when it
	// differs from Name: joined relations name columns alias.column but
	// output them as column.
	label string
}

// field returns the HASH field and index attribute name of the column.
func (c columnMeta) field() string {
	if c.Field != "" {
		return c.Field
	}
	return c.Name
}

// outputName returns the name of a result column that selects the column.
// It is not field(): a renamed column keeps its original HASH field.
func (c columnMeta) outputName() string {
	if c.label != "" {
		return c.label
	}
	return c.Name
}

// indexable reports whether a column type can be part of the index.
func indexable(t ColType) bool {
	return t.Kind.indexedAsNumeric() || t.Kind == KindString
}

// applyIndexPolicy decides which columns are indexed: every indexable column
// (up to maxIndexed) unless only is non-nil, in which case just those names.
func (t *tableMeta) applyIndexPolicy(only map[string]bool, noIndex map[string]bool) error {
	for name := range only {
		if _, ok := t.resolve(name); !ok {
			return errorf(adbc.StatusInvalidArgument, "index column %q does not exist in table %q", name, t.Name)
		}
	}
	n := 0
	for i := range t.Columns {
		c := &t.Columns[i]
		// Only names usable as RediSearch attributes are indexed.
		want := indexable(c.Type) && !noIndex[c.Name] && simpleName(c.Name)
		if only != nil {
			want = false
			for name := range only {
				if name == c.Name {
					want = indexable(c.Type) && simpleName(c.Name)
				}
			}
		}
		c.Indexed = want && n < maxIndexed
		if c.Indexed {
			n++
		}
	}
	return nil
}

type tableMeta struct {
	SnapshotArrow *arrowSegmentProjection `json:"snapshot_arrow,omitempty"`
	// DeclarationEpoch distinguishes fresh SQL/Arrow column declarations even
	// when replacement preserves the public table OID. Empty legacy epochs
	// remain empty through clones/rewrites; only fresh constructors assign one.
	DeclarationEpoch string            `json:"declaration_epoch,omitempty"`
	Declarations     []declarationMeta `json:"declarations,omitempty"`
	// Live descriptors own indexes and metadata, but never application HASHes.
	Live bool `json:"live,omitempty"`
	// LiveVersion changes with Arrow replacement, including identical schemas.
	// Unlike columns, it survives query projection/aliasing unchanged.
	LiveVersion           string `json:"live_version,omitempty"`
	liveRegistrationImage string // native registration reply for one guarded statement
	// LiveSchemaID identifies a named live schema's registry. Stored records
	// keep an empty Schema; readers restore the current logical schema name.
	// Empty for redis_live, whose records keep their original schema field.
	LiveSchemaID string `json:"live_schema_id,omitempty"`
	// Unmanaged descriptors own only catalog metadata, never source rows or
	// indexes. Their schema is pinned but source values remain live.
	Unmanaged         bool     `json:"unmanaged,omitempty"`
	UnmanagedForeign  bool     `json:"unmanaged_foreign,omitempty"`
	UnmanagedPrefixes []string `json:"unmanaged_prefixes,omitempty"`
	UnmanagedFilter   string   `json:"unmanaged_filter,omitempty"`
	PlainIndex        bool     `json:"plain_index,omitempty"`
	MaterializedSQL   string   `json:"materialized_sql,omitempty"`
	matviewRead       *matviewRead
	Unpopulated       bool         `json:"unpopulated,omitempty"`
	NamedIndexes      []namedIndex `json:"named_indexes,omitempty"`
	// SnapshotRows counts physical row versions (including tombstones) in the
	// current segment. Prior immutable segments carry their own expected counts.
	// Acquisition validates indexes and directories against these counts.
	SnapshotAccessID     string            `json:"snapshot_access_id,omitempty"`
	SnapshotLineage      string            `json:"snapshot_lineage,omitempty"`
	SnapshotImportSource string            `json:"snapshot_import_source,omitempty"`
	SnapshotSourceKey    bool              `json:"snapshot_source_key,omitempty"`
	SnapshotOverlay      bool              `json:"snapshot_overlay,omitempty"`
	SnapshotSegments     []snapshotSegment `json:"snapshot_segments,omitempty"`
	SnapshotRows         *int64            `json:"snapshot_rows,omitempty"`
	OID                  int64             `json:"oid,omitempty"`
	IndexOID             int64             `json:"index_oid,omitempty"`
	Foreign              bool              `json:"-"`
	Schema               string            `json:"schema"`
	Name                 string            `json:"name"`
	Columns              []columnMeta      `json:"columns"`

	// KeyPrefix and IndexName are fixed when the table is created, so that
	// RENAME TO only rewrites metadata. Empty for tables created before they
	// were recorded (then derived from the name).
	KeyPrefix string `json:"key_prefix,omitempty"`
	IndexName string `json:"index_name,omitempty"`
	// RetiredFields are HASH fields of dropped columns; they are never
	// reused, so dropped values cannot reappear. PendingCleanup are the ones
	// still being removed from existing rows in the background.
	RetiredFields  []string `json:"retired_fields,omitempty"`
	PendingCleanup []string `json:"pending_cleanup,omitempty"`
	// RekeyTo is set while RENAME TO moves the rows to a new key prefix (the
	// one named here), and writes are refused. PrefixGen is how often the
	// key prefix had been released when the table took it (see rekey.go).
	// Rewriting is set with RekeyTo when the move is ALTER COLUMN … TYPE
	// rewriting the rows under the same name (see alter_type.go).
	RekeyTo   string `json:"rekey_to,omitempty"`
	Rewriting bool   `json:"rewriting,omitempty"`
	PrefixGen int64  `json:"prefix_gen,omitempty"`
	// Comment is the table's COMMENT ON text (see comment.go).
	Comment string `json:"comment,omitempty"`
	// Checks are the table's CHECK constraints (see check.go).
	Checks []checkMeta `json:"checks,omitempty"`
	// PrimaryKey is the table's PRIMARY KEY, nil without one (see pkey.go).
	PrimaryKey *keyMeta `json:"primary_key,omitempty"`
	// Adopted is set for a table whose rows are HASHes that something else
	// (an application) wrote, registered without copying (unmanaged.go or live.go).
	// The driver doesn't own their keys: inserts require __key, wholesale
	// deletion requires explicit opt-in, and re-keying is refused.
	Adopted bool `json:"adopted,omitempty"`
	// KeyRows is set for a table whose rows are identified by their keys,
	// the system column __key, rather than by __rowid: an adopted table's
	// HASHes have whatever keys the application gave them, and no __rowid
	// field (see inplace.go). Its rows are the HASHes under the prefix whose
	// key has no ':' after it (isRowKey).
	KeyRows bool `json:"key_rows,omitempty"`
	// AppIndex is set for an adopted table that reads its rows through the
	// application's own search index (IndexName), which the driver never
	// creates, alters or drops (see appindex.go).
	AppIndex bool `json:"app_index,omitempty"`
	// readAt is when the metadata was read (or last found not to be moving),
	// for the checks in rekey.go.
	readAt time.Time
	// wrote lists what the statement wrote through this metadata, to be
	// deleted if the table turns out to have been dropped (discardWritten).
	wrote rowLog

	compactWindow *compactWindowGroupResult // completed grouped inputs, expanded on demand

	// In-memory relations (CTEs, derived tables) hold their rows here and
	// have no index or HASHes. Read them with memRows and memLen, and set
	// them with setMem: a derived table's or WITH query's rows are held by
	// position (memPos) until a reader needs maps (mem_rows.go).
	sourceKeys     []string
	isMem          bool
	retainedSource bool // immutable captured physical rows retain explicit system columns
	mem            []map[string]Value
	memPos         *memPositional
	planConstants  map[string]Value // query-only immutable facts, never persisted

	orderedPrefix  *orderedPrefixWindow // prepared for a derived window with an ordered limit
	fullProjection *fullJoinProjection  // optional positional input to such a window
	// dups are the names (in lower case) that more than one column of an
	// in-memory relation has (see nameColumns).
	dups map[string]bool
	// join is set for the relation produced by a FROM clause with joins; its
	// rows are computed when the query is scanned.
	join  *joinPlan
	group *groupedRelation
	// view is set for a simple view, computed when the query is scanned.
	view *lazyView
	// lazy is set for a derived table or CTE that reads an enclosing
	// query, computed when the query is scanned (see lazyRelation).
	lazy *lazyRelation
}

// resolve uses stored SQL identifier spelling. The parser folds unquoted names;
// quoted identifiers retain their exact spelling.
func (t *tableMeta) resolve(name string) (int, bool) {
	return resolveColumn(t.Columns, name)
}

// resolveColumn is resolve for a list of columns (a table's or a view's).
func resolveColumn(cols []columnMeta, name string) (int, bool) {
	for i, c := range cols {
		if c.Name == name {
			return i, true
		}
	}
	return -1, false
}

func (t *tableMeta) column(name string) (columnMeta, bool) {
	switch {
	case t.isMem && !t.retainedSource:
	case t.KeyRows && (name == keyField):
		return columnMeta{Name: keyField, Type: typeString}, true
	case t.SnapshotSourceKey && name == keyField:
		return snapshotSourceKeyColumn(), true
	case !t.KeyRows && (name == rowIDField):
		return columnMeta{Name: rowIDField, Type: typeInt64, Indexed: true}, true
	}
	if i, ok := t.resolve(name); ok {
		return t.Columns[i], true
	}
	if t.group != nil {
		for _, c := range t.group.hidden {
			if c.Name == name {
				return c, true
			}
		}
	}
	if t.join != nil {
		for _, item := range t.join.items {
			for _, c := range item.base.scanColumns() {
				if name != item.prefix+c.Name {
					continue
				}
				c.label = c.outputName()
				c.Name, c.Field, c.Indexed = name, name, false
				return c, true
			}
		}
	}
	return columnMeta{}, false
}

func (t *tableMeta) types() map[string]ColType {
	m := make(map[string]ColType, len(t.Columns)+1)
	if t.KeyRows {
		m[keyField] = typeString
	} else {
		m[rowIDField] = typeInt64
	}
	for _, c := range t.Columns {
		m[c.Name] = c.Type
	}
	if t.SnapshotSourceKey {
		m[keyField] = typeString
	}
	if t.join != nil {
		for _, item := range t.join.items {
			if item.tag != "" {
				m[item.tag] = typeBool
			}
			for _, rel := range item.relations() {
				if rel.presence != "" {
					m[rel.presence] = typeBool
				}
			}
			for _, c := range item.base.scanColumns() {
				m[item.prefix+c.Name] = c.Type
			}
		}
	}
	return m
}

// isSystemColumn reports whether a column name is a system column of a
// table: __rowid, or __key for a table with KeyRows.
func isSystemColumn(name string) bool {
	return (name == rowIDField) || (name == keyField)
}

func escapeKeyPart(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' || c == ':' || c == '{' || c == '}' || c == '*' || c == '?' || c == '[' || c == ']' || c == '\\' || c <= ' ' || c == 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func tableKeySuffix(schema, table string) string {
	return escapeKeyPart(schema) + ":" + escapeKeyPart(table)
}

func metaKey(schema, table string) string {
	return metaPrefix + "table:" + tableKeySuffix(schema, table)
}
func seqKey(schema, table string) string    { return metaPrefix + "seq:" + tableKeySuffix(schema, table) }
func tablesKey(schema string) string        { return metaPrefix + "tables:" + escapeKeyPart(schema) }
func rowPrefix(schema, table string) string { return tableKeySuffix(schema, table) + ":" }
func indexName(schema, table string) string { return "idx:" + tableKeySuffix(schema, table) }

func (t *tableMeta) index() string {
	if t.IndexName != "" {
		return t.IndexName
	}
	return indexName(t.Schema, t.Name)
}

func (t *tableMeta) prefix() string {
	if t.KeyPrefix != "" {
		return t.KeyPrefix
	}
	return rowPrefix(t.Schema, t.Name)
}

// keyTagPrefix starts the name of an integer column's TAG key mirror in a
// managed index (keyTagAttr).
const keyTagPrefix = "__adbc_ktag_"

// keyTagMirrors: new managed indexes have TAG key mirrors, on Flex and on
// RAM (keyTagMirrorBudget). Tests clear it to create indexes as drivers
// before the mirror did.
var keyTagMirrors = true

// keyTagAttr is the TAG attribute that mirrors an integer column of a
// managed index (#677): the column's own HASH field indexed a second time, as
// the exact decimal text the driver stores. A NUMERIC point term reads a
// whole range of entries: about 45 us on RAM, and about 2-30 ms on SF1
// lineitem with Search on disk. A TAG term is one lookup, about 1.4 us and
// 40 us, so a key union is a union of TAG terms (keyTagUnionQuery). The
// mirror adds no HASH field and no column. On RAM (Search 8.8) it costs
// about 123 bytes of index memory per distinct value and about 10% more load
// time for two mirrored columns; single-row writes were unchanged. Columns
// with a Search alias or an unsafe field name keep NUMERIC alone.
func keyTagAttr(c columnMeta) (string, bool) {
	if !c.Type.Kind.isInteger() || c.SearchAlias != "" || c.Encoding != "" || c.App != nil ||
		!simpleName(c.field()) || strings.HasPrefix(c.field(), "__") {
		return "", false
	}
	return keyTagPrefix + c.field(), true
}

// flexIndexFieldBudget is the most attributes a new managed index gets from
// TAG key mirrors (#862), with Flex and on RAM, so that a table mirrors the
// same columns in both modes (#677). Mirrors are added in column order while
// the index stays within it; a column without one keeps its NUMERIC attribute
// and the NUMERIC key union. On Redis Software 8.2.6-58 (Search 8.8.8, Search on
// disk, one shard with 256 MiB of RAM), a 64-row HSET pipe into one index
// took about 0.1 s up to 94 attributes, some took 0.4-0.9 s from 97 to 102,
// and most took 0.9-1.9 s from 104. About nine 129-attribute indexes (a
// 64-column table of integers, each mirrored) with 512 rows each hung the
// shard in a write-buffer stall. 90 leaves room below that onset. A table
// with more indexed columns than the budget gets no mirrors and still passes
// it; declare NOINDEX on columns that are never filtered or joined on.
const flexIndexFieldBudget = 90

// indexAttrArgs returns the FT.CREATE / FT.ALTER attribute definition of an
// indexed column: with a Flex plain index, an integer column's NUMERIC
// attribute is followed by its TAG key mirror (keyTagAttr). Other indexes
// built from it (live tables, adoption, FT.ALTER on RAM) get no mirror; a
// new managed layout, Flex or RAM, gets its mirrors from indexCreateArgs,
// which limits the mirrors of a new index to flexIndexFieldBudget.
func indexAttrArgs(c columnMeta) []any { return indexAttrArgsMirror(c, c.PlainIndex) }

// indexAttrArgsMirror is indexAttrArgs, without a TAG key mirror unless
// mirror is set.
func indexAttrArgsMirror(c columnMeta, mirror bool) []any {
	attr := []any{c.field()}
	if c.SearchAlias != "" {
		attr = append(attr, "AS", c.SearchAlias)
	}
	if c.PlainIndex {
		if c.Type.Kind == KindString {
			// Flex reads managed values through exact directories. Keep empty
			// values in their HASHes without creating native empty-term postings.
			return append(attr, "TAG", "SEPARATOR", tagSeparator, "CASESENSITIVE")
		}
		return keyTagMirrorArgs(append(attr, "NUMERIC"), c, mirror)
	}
	if c.Type.Kind == KindString {
		return append(attr, "TAG", "SEPARATOR", tagSeparator, "CASESENSITIVE", "INDEXEMPTY", "SORTABLE", "UNF")
	}
	return keyTagMirrorArgs(append(attr, "NUMERIC", "SORTABLE"), c, mirror)
}

// keyTagMirrorArgs appends c's TAG key mirror (keyTagAttr) to its attribute
// definition attr when mirror is set and c has one.
func keyTagMirrorArgs(attr []any, c columnMeta, mirror bool) []any {
	if tag, ok := keyTagAttr(c); ok && keyTagMirrors && mirror {
		attr = append(attr, c.field(), "AS", tag, "TAG", "SEPARATOR", tagSeparator, "CASESENSITIVE")
	}
	return attr
}

// Registry of key prefixes and index names in use. A renamed table keeps its
// prefix and index, so a new table with the old name must get different ones.
// namesNextKey holds, for each table name (its plain key prefix), the last N
// its prefixes were given.
const (
	prefixesKey  = metaPrefix + "prefixes"
	indexesKey   = metaPrefix + "indexes"
	cleanupKey   = metaPrefix + "cleanup"
	namesNextKey = metaPrefix + "names:next"
	// adoptedKey (SET) lists the key prefixes of adopted tables, which no
	// new table's prefix may overlap (see adoptedOverlap).
	adoptedKey = metaPrefix + "adopted"
	// droppedAdoptedKey (SET) lists the key prefixes of adopted tables that
	// were dropped. DROP TABLE releases them as any table's, so that no new
	// table takes them, but the HASHes stay: they are the application's,
	// and redis-adbc sweep leaves them alone (see sweep.go).
	droppedAdoptedKey = metaPrefix + "adopted:dropped"
)

// tableNames are the key prefix and index name a table takes: for N = 1,
// <schema>:<table>: and idx:<schema>:<table>, otherwise the same with ~N.
type tableNames struct {
	base          string // the plain prefix, which namesNextKey counts by
	prefix, index string
	n             int64
	temp          bool
}

func namesFor(schema, table string, n int64) tableNames {
	base := rowPrefix(schema, table)
	nm := tableNames{base: base, prefix: base, index: indexName(schema, table), n: n, temp: isTempSchema(schema)}
	if n > 1 {
		suffix := "~" + strconv.FormatInt(n, 10)
		nm.prefix = strings.TrimSuffix(base, ":") + suffix + ":"
		nm.index += suffix
	}
	return nm
}

// lastNames returns the N of the last names handed out for a table name.
// The counter only saves probing: every candidate is still checked.
func (s *store) lastNames(ctx context.Context, c interface {
	HGet(context.Context, string, string) *goredis.StringCmd
}, schema, table string) (int64, error) {
	if isTempSchema(schema) {
		return s.tempLastNames(rowPrefix(schema, table)), nil
	}
	n, err := c.HGet(ctx, namesNextKey, rowPrefix(schema, table)).Int64()
	if errors.Is(err, goredis.Nil) {
		return 0, nil
	}
	return n, err
}

// claimNames reserves the key prefix and index name of a new table: the
// first names after the last ones handed out for its name whose prefix no
// table has ever had (it is neither reserved in prefixesKey nor counted in
// releasedKey) and whose index name is free. A prefix that was released may
// still have rows: a statement that read a dropped table's metadata goes on
// writing until it finds out, and one that crashed never does.
//
// Each candidate is reserved with SADD, then checked against releasedKey in
// the same pipeline (one hash slot, so in order): a prefix that was free
// when it was added can't be released later, since only its owner releases
// it. Temporary schemas don't count releases; their connection remembers
// every prefix it handed out instead (see tempSpace).
func (s *store) claimNames(ctx context.Context, schema, table string, access ...string) (tableNames, error) {
	if nm, ok := snapshotNames(ctx, schema, table, access...); ok {
		if err := s.ownSnapshotData(ctx, snapshotDataID(nm.prefix), nm.prefix); err != nil {
			return tableNames{}, err
		}
		return nm, nil
	}
	last, err := s.lastNames(ctx, s.redis(ctx), schema, table)
	if err != nil {
		return tableNames{}, wrapRedis(err, "failed to reserve a key prefix")
	}
	for n := last + 1; n < last+10000; n++ {
		nm := namesFor(schema, table, n)
		if nm.temp && s.tempUsedPrefix(nm.prefix) {
			continue
		}
		// The pipeline is sent once (see onceCmd): sent again, its SADDs
		// would find the names taken.
		pipe := s.redis(ctx).Pipeline()
		addP := once(ctx, pipe, "SADD", prefixesKey, nm.prefix)
		addI := pipe.SAdd(ctx, indexesKey, nm.index)
		var released *goredis.BoolCmd
		if !nm.temp {
			released = pipe.HExists(ctx, releasedKey, nm.prefix)
			pipe.HSet(ctx, namesNextKey, nm.base, n)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return tableNames{}, wrapRedis(err, "failed to reserve a key prefix")
		}
		adopted := scanSet(ctx, s.redis(ctx), adoptedKey)
		if err := adopted.Err(); err != nil {
			return tableNames{}, err
		}

		gotP, _ := addP.Int64()
		var foreign bool
		var ferr error
		if p := adoptedOverlap(adopted.Val(), nm.prefix); p != "" {
			ferr = adoptedOverlapErr(schema, table, p)
		} else if gotP == 1 && addI.Val() == 1 && (released == nil || !released.Val()) {
			if foreign, ferr = s.foreignIndex(ctx, nm); ferr == nil && !foreign {
				s.noteTempNames(nm)
				return nm, nil
			}
		}
		// Give back what this candidate got.
		pipe = s.redis(ctx).Pipeline()
		if gotP == 1 {
			pipe.SRem(ctx, prefixesKey, nm.prefix)
		}
		if addI.Val() == 1 {
			pipe.SRem(ctx, indexesKey, nm.index)
		}
		if pipe.Len() > 0 {
			if _, err := pipe.Exec(ctx); err != nil {
				return tableNames{}, wrapRedis(err, "failed to reserve a key prefix")
			}
		}
		if ferr != nil {
			return tableNames{}, ferr
		}
	}
	return tableNames{}, errorf(adbc.StatusInternal, "could not reserve a unique key prefix for %q", rowPrefix(schema, table))
}

// freeNames is claimNames inside a transaction that watches prefixesKey,
// indexesKey and releasedKey: it only reads, and the caller reserves the
// names it returns in the transaction (reserveNames).
func (s *store) freeNames(ctx context.Context, tx redisWatchTx, schema, table string) (tableNames, error) {
	last, err := s.lastNames(ctx, tx, schema, table)
	if err != nil {
		return tableNames{}, err
	}
	for n := last + 1; n < last+10000; n++ {
		nm := namesFor(schema, table, n)
		if nm.temp && s.tempUsedPrefix(nm.prefix) {
			continue
		}
		var usedP, usedI, released *goredis.BoolCmd
		var adopted *goredis.StringSliceCmd
		if _, err := tx.Pipelined(ctx, func(p goredis.Pipeliner) error {
			usedP = p.SIsMember(ctx, prefixesKey, nm.prefix)
			usedI = p.SIsMember(ctx, indexesKey, nm.index)
			if !nm.temp {
				released = p.HExists(ctx, releasedKey, nm.prefix)
			}
			adopted = scanSet(ctx, tx, adoptedKey)
			if err := adopted.Err(); err != nil {
				return err
			}
			return nil
		}); err != nil {
			return tableNames{}, err
		}
		if p := adoptedOverlap(adopted.Val(), nm.prefix); p != "" {
			return tableNames{}, adoptedOverlapErr(schema, table, p)
		}
		if !usedP.Val() && !usedI.Val() && (released == nil || !released.Val()) {
			foreign, err := s.foreignIndex(ctx, nm)
			if err != nil {
				return tableNames{}, err
			}
			if !foreign {
				return nm, nil
			}
		}
	}
	return tableNames{}, errorf(adbc.StatusInternal, "could not reserve a unique key prefix for %q", rowPrefix(schema, table))
}

// reserveNames adds the commands that reserve names found by freeNames to a
// transaction; noteTempNames must follow once it has committed.
func reserveNames(ctx context.Context, p goredis.Pipeliner, nm tableNames) {
	if snapshotOf(ctx) != nil {
		return
	} // UUID ownership and snapshot references replace legacy registries.
	p.SAdd(ctx, prefixesKey, nm.prefix)
	p.SAdd(ctx, indexesKey, nm.index)
	if !nm.temp {
		p.HSet(ctx, namesNextKey, nm.base, nm.n)
	}
}

// adoptedOverlap returns the adopted prefix (if any) that overlaps prefix:
// keys could be under both, so a new table's rows would mix with an
// application's HASHes.
func adoptedOverlap(adopted []string, prefix string) string {
	for _, p := range adopted {
		if strings.HasPrefix(p, prefix) || strings.HasPrefix(prefix, p) {
			return p
		}
	}
	return ""
}

func adoptedOverlapErr(schema, table, adopted string) error {
	return errorf(adbc.StatusAlreadyExists, "table %q.%q would have its rows under the key prefix %q of an adopted table's HASHes; use another schema",
		displaySchema(schema), table, adopted)
}

// refuseAdopted refuses what an adopted table can't do. Its keys are an
// application's: the driver never allocates row ids among them or moves
// them to new keys. TRUNCATE uses a separate, explicitly enabled path.
func refuseAdopted(meta *tableMeta, what string) error {
	if !meta.Adopted {
		return nil
	}
	return errorf(adbc.StatusNotImplemented, "%s isn't supported on %q.%q, whose rows are HASHes adopted in place (redis-adbc adopt) under %q",
		what, displaySchema(meta.Schema), meta.Name, meta.prefix())
}

// foreignIndex reports whether a search index that isn't the driver's has
// the index name of free names (names that no table has, see claimNames).
// The callers drop an index of that name with its documents (FT.DROPINDEX
// … DD), as a leftover of a CREATE or DROP that was interrupted after the
// index was created or before it was dropped. Such a leftover is a HASH
// index on just the names' prefix, without a filter, and has no documents:
// no table ever wrote rows under a prefix that is free. Any other index of
// that name was created by someone else, such as an application with its
// own idx:<schema>:<table>, and DD would delete its HASHes. Its names are
// then taken, and the caller tries the next ones.
func (s *store) foreignIndex(ctx context.Context, nm tableNames) (bool, error) {
	reply, err := s.searchDo(ctx, nm.index, "FT.INFO", nm.index).Result()
	if err != nil {
		switch {
		case isUnknownIndex(err):
			return false, nil
		case strings.HasPrefix(err.Error(), "NOPERM"):
			// Redis refuses FT.INFO on an index whose key prefixes the ACL
			// user may not read, and the names' prefix isn't one of them
			// (the user is creating a table there): it isn't a leftover.
			return true, nil
		}
		return false, wrapRedis(err, "failed to check the search index "+nm.index)
	}
	info := indexInfoOf(reply)
	leftover := info.keyType == "HASH" && len(info.prefixes) == 1 && info.prefixes[0] == nm.prefix &&
		info.filter == "" && info.numDocs == 0
	return !leftover, nil
}

// indexInfo is what FT.INFO says about an index's definition and size.
type indexInfo struct {
	keyType  string
	prefixes []string
	filter   string
	numDocs  int64
	failures int64 // hash_indexing_failures
	// indexing is set while the index is still indexing existing keys,
	// percent how far it is (1 when done).
	indexing bool
	percent  float64
	// lastError and lastErrorKey are the last indexing failure.
	lastError, lastErrorKey string
	// attrs are the attributes: each one's identifier, attribute name, type
	// and options (SORTABLE, SEPARATOR ",", …).
	attrs []indexAttr
	// gcCycles is gc_stats.total_cycles, the completed GC cycles, when the
	// reply has it (gcKnown).
	gcCycles int64
	gcKnown  bool
}

type indexAttr struct {
	identifier, name, typ string
	options               []string
}

// redisReplyMap normalizes a RESP3 map. The generic go-redis command parser
// returns map[any]any; map[string]any is also accepted for fixtures and typed
// callers.
func redisReplyMap(reply any) (map[string]any, bool) {
	switch m := reply.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, v := range m {
			if key, ok := k.(string); ok {
				out[key] = v
			}
		}
		return out, true
	default:
		return nil, false
	}
}

// redisReplyFields normalizes an alternating RESP2 name/value list or a
// RESP3 map.
func redisReplyFields(reply any) (map[string]any, bool) {
	if fields, ok := redisReplyMap(reply); ok {
		return fields, true
	}
	list, ok := reply.([]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]any, len(list)/2)
	for i := 0; i+1 < len(list); i += 2 {
		if key, ok := list[i].(string); ok {
			out[key] = list[i+1]
		}
	}
	return out, true
}

func redisReplyInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case uint64:
		if n <= uint64(^uint64(0)>>1) {
			return int64(n), true
		}
	case uint:
		return int64(n), true
	case string:
		parsed, err := strconv.ParseInt(n, 10, 64)
		return parsed, err == nil
	}
	return 0, false
}

// indexInfoOf reads an FT.INFO reply: a flat list of names and values in
// RESP2, or a map with map-valued definitions and attributes in RESP3.
func indexInfoOf(reply any) indexInfo {
	var info indexInfo
	fields, _ := redisReplyFields(reply)
	for k, value := range fields {
		switch k {
		case "index_definition":
			def, _ := redisReplyFields(value)
			info.keyType = fmt.Sprint(def["key_type"])
			if def["key_type"] == nil {
				info.keyType = ""
			}
			if ps, ok := def["prefixes"].([]any); ok {
				for _, p := range ps {
					info.prefixes = append(info.prefixes, fmt.Sprint(p))
				}
			}
			if def["filter"] != nil {
				info.filter = fmt.Sprint(def["filter"])
			}
		case "num_docs":
			info.numDocs, _ = strconv.ParseInt(fmt.Sprint(value), 10, 64)
		case "hash_indexing_failures":
			info.failures, _ = strconv.ParseInt(fmt.Sprint(value), 10, 64)
		case "indexing":
			info.indexing = fmt.Sprint(value) != "0"
		case "percent_indexed":
			info.percent, _ = strconv.ParseFloat(fmt.Sprint(value), 64)
		case "Index Errors":
			errs, _ := redisReplyFields(value)
			info.lastError = fmt.Sprint(errs["last indexing error"])
			info.lastErrorKey = fmt.Sprint(errs["last indexing error key"])
		case "gc_stats":
			gc, _ := redisReplyFields(value)
			if n, err := strconv.ParseInt(fmt.Sprint(gc["total_cycles"]), 10, 64); err == nil && gc["total_cycles"] != nil {
				info.gcCycles, info.gcKnown = n, true
			}
		case "attributes":
			attrs, _ := value.([]any)
			for _, a := range attrs {
				info.attrs = append(info.attrs, indexAttrOf(a))
			}
		}
	}
	return info
}

func indexAttrOf(reply any) indexAttr {
	if fields, ok := redisReplyMap(reply); ok { // RESP3
		at := indexAttr{identifier: fmt.Sprint(fields["identifier"]), name: fmt.Sprint(fields["attribute"]), typ: fmt.Sprint(fields["type"])}
		if fields["SEPARATOR"] != nil {
			at.options = append(at.options, "SEPARATOR "+fmt.Sprint(fields["SEPARATOR"]))
		}
		if flags, ok := fields["flags"].([]any); ok {
			for _, flag := range flags {
				at.options = append(at.options, fmt.Sprint(flag))
			}
		}
		return at
	}
	parts, _ := reply.([]any) // RESP2
	var at indexAttr
	for j := 0; j < len(parts); j++ {
		name := fmt.Sprint(parts[j])
		switch {
		case j+1 < len(parts) && (name == "identifier" || name == "attribute" || name == "type"):
			v := fmt.Sprint(parts[j+1])
			j++
			switch name {
			case "identifier":
				at.identifier = v
			case "attribute":
				at.name = v
			default:
				at.typ = v
			}
		case j+1 < len(parts) && name == "SEPARATOR":
			at.options = append(at.options, name+" "+fmt.Sprint(parts[j+1]))
			j++
		default:
			at.options = append(at.options, name)
		}
	}
	return at
}

// updateTable applies fn to a table's metadata with optimistic locking
// (WATCH/MULTI); extra adds commands to the same transaction.
func (s *store) updateTable(ctx context.Context, schema, table string, fn func(*tableMeta) error,
	extra func(goredis.Pipeliner)) error {
	return s.updateTableTx(ctx, schema, table, false, func(m *tableMeta, _ int64) error { return fn(m) }, extra)
}

// updateTableTx is updateTable for a change that may depend on the table's
// row id high-water mark: with atRowID, fn gets the last row id allocated
// (0 if none), and the change only commits if no row ids were allocated
// meanwhile. Without it, fn gets 0.
func (s *store) updateTableTx(ctx context.Context, schema, table string, atRowID bool,
	fn func(m *tableMeta, lastRowID int64) error, extra func(goredis.Pipeliner), extraWatch ...string) error {
	key, seq := metaKey(schema, table), seqKey(schema, table)
	watch := append([]string{key}, extraWatch...)
	if atRowID {
		watch = append(watch, seq)
	}
	for attempt := 0; attempt < 20; attempt++ {
		err := watchRedis(ctx, s.redis(ctx), func(tx redisWatchTx) error {
			m, err := s.getTableWith(ctx, tx, schema, table)
			if err != nil {
				return err
			}
			if m.Unmanaged {
				return unmanagedUnsupported("managed metadata changes")
			}
			var last int64
			if atRowID {
				if last, err = tx.Get(ctx, seq).Int64(); err != nil && !errors.Is(err, goredis.Nil) {
					return err
				}
			}
			if err := fn(m, last); err != nil {
				return err
			}
			if err := s.assignCatalogOIDs(ctx, m); err != nil {
				return err
			}
			raw, err := marshalMeta(m)
			if err != nil {
				return err
			}
			_, err = tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
				p.Set(ctx, key, raw, 0)
				if extra != nil {
					extra(p)
				}
				return nil
			})
			return err
		}, watch...)
		if errors.Is(err, goredis.TxFailedErr) {
			continue // concurrent change (or insert): retry
		}
		return wrapRedis(err, "failed to update table metadata")
	}
	return errorf(adbc.StatusIO, "table %q.%q is being changed concurrently; try again", displaySchema(schema), table)
}

// ---- errors ----

func errorf(code adbc.Status, format string, args ...any) error {
	return adbc.Error{Code: code, Msg: "[redis] " + fmt.Sprintf(format, args...)}
}

func tableNotFound(schema, table string) error {
	return stateErrorf(stateUndefinedTable, "table %q.%q does not exist", displaySchema(schema), table)
}

func wrapRedis(err error, context string) error {
	if err == nil {
		return nil
	}
	var ae adbc.Error
	if errors.As(err, &ae) {
		return err
	}
	// The statement was cancelled (see cancel.go), or a value didn't
	// convert (see sqlstate.go).
	return wrapErr(adbc.StatusIO, err, context)
}

func redisCrossSlotRefusal(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := strings.ToLower(native.Error())
	return strings.HasPrefix(message, "crossslot ")
}

func sameNativeRedisError(a, b error) bool {
	left, leftOK := a.(interface {
		error
		RedisError()
	})
	right, rightOK := b.(interface {
		error
		RedisError()
	})
	return leftOK && rightOK && left.Error() == right.Error()
}

// ---- store ----

type store struct {
	liveTables    bool
	livePointHint atomic.Pointer[livePointIndexHint]
	liveExecution bool // isolated executor for live DML
	// liveResolve resolves named live schemas for the isolated live executor,
	// which has no catalog access of its own.
	liveResolve func(context.Context, string) (liveRef, bool, error)
	// schemaOwnershipLive makes SQL CREATE SCHEMA create live schemas.
	schemaOwnershipLive               bool
	writerDomain                      [32]byte // scheduling hint only, never a Redis proof
	sharedMu                          sync.Mutex
	sharedAcquiring                   bool
	sharedView                        *sharedReadView
	readerNamespace                   string
	restrictedReader                  bool
	readerKeys                        snapshotReaderKeyCache
	controlScript                     snapshotControlExecutor
	rowBatchScript                    snapshotControlExecutor
	indexNotifyScript                 snapshotControlExecutor
	pointReadScript                   snapshotControlExecutor
	metadataReadHint                  atomic.Pointer[snapshotMetadataReadHint]
	atomicUnmanagedRoutingUnavailable atomic.Bool
	hashBatchReadsDisabled            bool
	standardArrowProfile              bool
	arrowInsertBatchRows              int
	compactionScript                  snapshotControlExecutor
	snapshots                         bool
	compactor                         *snapshotCompactor
	flex                              bool
	flexUndecided                     bool // auto detection didn't decide; default mode (see resolveFlex)
	keyTags                           keyTagCache
	foreignIndexes                    bool
	foreignIndexesMode                string
	foreignDiscovery                  string // foreign_indexes_discovery: "" or "open", "reference", "existing"
	searchCapsOnce                    sync.Once
	searchCaps                        [2]int64

	searchAggregateCapKnown bool // initialized with searchCapsOnce
	// A native client is a *goredis.Client, or a *goredis.ClusterClient when the
	// server exposes the OSS Cluster API.
	client goredis.UniversalClient

	// Background dropped-column cleanups and string column checks (see
	// tags.go) running on this connection, and the number of cluster shards
	// (see store.shards).
	mu         sync.Mutex
	cleaning   map[string]bool
	tagChecks  map[string]time.Time
	shardCount int

	// The connection's temporary tables and views (see temp.go).
	temp tempSpace

	// retired are clients replaced by another one with other timeouts (see
	// connectionImpl.setTimeouts), closed with the connection.
	retired []goredis.UniversalClient

	// rekeys are the re-keys this connection is running or settling, which
	// Close stops (see stopRekeys); closed is set once Close has begun. The
	// client stays set after Close, closed.
	rekeys        map[*rekeyRun]struct{}
	executions    map[*executionTransport]struct{} // operation cleanup may outlive socket interruption
	idleExecution *executionPool                   // at most one fully drained, exclusively reusable pool
	closed        bool
}

// onceCmd is a command that go-redis must not send again when it fails.
// go-redis re-sends most commands after a timeout or a broken connection,
// though Redis may have run them already. That is harmless for most of the
// driver's commands, but not for these:
//   - Search commands. A repeated FT.CURSOR READ returns the next page, so
//     the rows of the page that timed out would be missing from the result;
//     a repeated FT.CREATE or FT.ALTER fails ("already exists", "Duplicate
//     field"); and repeating a slow FT.AGGREGATE just loads the server more.
//   - Commands whose reply the driver acts on: SET … NX and SADD, which
//     would report that the first attempt's key or member already exists.
//
// A pipeline with one of them in it isn't sent again either.
type onceCmd struct{ *goredis.Cmd }

func (onceCmd) NoRetry() bool { return true }

// processor is a client, or a cluster node's client.
type processor interface {
	Process(ctx context.Context, cmd goredis.Cmder) error
}

// once runs a command that must not be sent twice (see onceCmd).
func once(ctx context.Context, c processor, args ...any) *goredis.Cmd {
	cmd := goredis.NewCmd(ctx, args...)
	_ = c.Process(ctx, onceCmd{cmd})
	return cmd
}

// searchConn sends FT.* commands, each once (see onceCmd).
type searchConn struct{ c processor }

func (n searchConn) Do(ctx context.Context, args ...any) *goredis.Cmd { return once(ctx, n.c, args...) }

// search returns the connection used for FT.* commands. On a cluster every
// search command for an index (including FT.CURSOR READ, whose cursor lives
// on the node that created it) goes to the same node, which coordinates the
// query across shards.
func (c searchConn) endpoint() string {
	switch client := c.c.(type) {
	case *goredis.Client:
		return client.Options().Addr
	case *directRedisClient:
		return client.cfg.single.Addr
	default:
		return ""
	}
}

func (s *store) search(ctx context.Context, index string) (searchConn, error) {
	cc, ok := s.redis(ctx).(*goredis.ClusterClient)
	if !ok {
		return searchConn{s.redis(ctx)}, nil
	}
	node, err := cc.MasterForKey(ctx, index)
	if err != nil {
		return searchConn{}, wrapRedis(err, "failed to pick a node for search")
	}
	return searchConn{node}, nil
}

// searchDo runs one FT.* command for an index.
func (s *store) searchDo(ctx context.Context, index string, args ...any) *goredis.Cmd {
	node, err := s.search(ctx, index)
	if err != nil {
		cmd := goredis.NewCmd(ctx, args...)
		cmd.SetErr(err)
		return cmd
	}
	return node.Do(ctx, args...)
}

func (s *store) getTable(ctx context.Context, schema, table string) (*tableMeta, error) {
	if schema == liveSchema && s.liveTables {
		return s.liveTable(ctx, liveRef{schema: liveSchema}, table)
	}
	if schema == foreignSchema && !s.snapshots {
		return s.foreignTable(ctx, table)
	}
	meta, err := s.getTableMetadata(ctx, schema, table)
	if err != nil {
		return nil, err
	}
	if meta.Live {
		return meta, nil
	}
	if err := s.validateSnapshotTable(ctx, meta); err != nil {
		return nil, err
	}
	return meta, nil
}

// Metadata/reference publication does not need to open unrelated row indexes.
func (s *store) getTableMetadata(ctx context.Context, schema, table string) (*tableMeta, error) {
	if schema == liveSchema && s.liveTables {
		return s.liveTable(ctx, liveRef{schema: liveSchema}, table)
	}
	if s.liveExecution {
		if ref, ok, err := s.liveSchemaRef(ctx, schema); err != nil {
			return nil, err
		} else if ok {
			return s.liveTable(ctx, ref, table)
		}
		return nil, errLiveManagedSource()
	}
	if sharedSnapshotScope(ctx) && (isTempSchema(schema) || isTempAlias(schema)) {
		return nil, sharedSnapshotUnsupported()
	}
	if schema == foreignSchema && !s.snapshots {
		return s.foreignTable(ctx, table)
	}
	readAt := time.Now()
	raw, err := s.readSnapshotMetadataString(ctx, metaKey(schema, table))
	if errors.Is(err, goredis.Nil) {
		// Live schemas never hold managed tables. Consult the live name map
		// only after a managed miss, so managed lookups keep their reads.
		if s.liveTables {
			if ref, ok, err := s.liveSchemaRef(ctx, schema); err != nil {
				return nil, err
			} else if ok {
				return s.liveTable(ctx, ref, table)
			}
		}
		return nil, tableNotFound(schema, table)
	}
	if err != nil {
		return nil, wrapRedis(err, "failed to read table metadata")
	}
	var meta tableMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return nil, errorf(adbc.StatusInternal, "corrupt metadata for table %q.%q: %v", schema, table, err)
	}
	if err := s.hydrateTableMetadata(ctx, &meta, readAt); err != nil {
		return nil, err
	}
	return &meta, nil
}

// describeTable loads a table descriptor for catalog discovery, which reads
// metadata and never rows. An unmanaged registration's descriptor is catalog
// metadata in the pinned generation, so a shared read view describes it here;
// statements that plan or read its source rows use getTable, which still
// refuses (#814). Live tables keep liveTable's refusal.
func (s *store) describeTable(ctx context.Context, schema, table string) (*tableMeta, error) {
	meta, err := s.getTableMetadata(context.WithValue(ctx, catalogDescriptorKey{}, true), schema, table)
	if err == nil && !meta.Live {
		err = validateSnapshotDescriptor(ctx, meta)
	}
	return meta, err
}

// Apply the same local metadata policy to ordinary loads and already-decoded
// private descriptors. This does not open an index or replace snapshot proofs.
func (s *store) hydrateTableMetadata(ctx context.Context, meta *tableMeta, readAt time.Time) error {
	if meta.Unmanaged {
		meta.Foreign = meta.UnmanagedForeign
		// The registration is pinned catalog metadata; its source rows are not.
		if sharedSnapshotScope(ctx) && !catalogDescriptorOnly(ctx) {
			return unmanagedUnsupported("shared read snapshots")
		}
	}
	if _, pending := snapshotDeferredIndex(ctx, meta); pending {
		meta.SnapshotOverlay = true
	}
	if (s.flex || meta.PlainIndex) && !meta.Unmanaged && (meta.Adopted || meta.KeyRows || meta.AppIndex || meta.Foreign) {
		return flexUnsupported("adopted and application indexes")
	}
	if s.flex && !s.snapshots && meta.MaterializedSQL != "" {
		return flexUnsupported("materialized views")
	}
	if meta.PlainIndex && !s.flex {
		return s.flexTableRequired(meta)
	}
	meta.readAt = readAt
	hydrateCatalogOIDs(meta)
	return nil
}

func (s *store) tableExists(ctx context.Context, schema, table string) (bool, error) {
	n, err := s.redis(ctx).Exists(ctx, metaKey(schema, table)).Result()
	if err != nil {
		return false, wrapRedis(err, "failed to check table")
	}
	return n > 0, nil
}

// createTable registers the table metadata and creates its search index.
// It returns false (and no error) if the table exists and ifNotExists is set.
func (s *store) createTable(ctx context.Context, meta *tableMeta, ifNotExists bool) (bool, error) {
	if err := s.checkWritableSchema(ctx, meta.Schema); err != nil && !(meta.Schema == foreignSchema && snapshotImporting(ctx)) {
		return false, err
	}
	if err := s.refuseImplicitSystemSchema(ctx, meta.Schema); err != nil {
		return false, err
	}
	if len(meta.Columns) == 0 {
		return false, errorf(adbc.StatusInvalidArgument, "table %q must have at least one column", meta.Name)
	}
	meta.PlainIndex = s.flex
	for i := range meta.Columns {
		meta.Columns[i].PlainIndex = s.flex
	}
	seen := map[string]bool{}
	for _, c := range meta.Columns {
		if c.Name == "" {
			return false, errorf(adbc.StatusInvalidArgument, "column names must not be empty")
		}
		if c.Name == rowIDField || strings.HasPrefix(c.Name, "__") {
			return false, errorf(adbc.StatusInvalidArgument, "column name %q is reserved", c.Name)
		}
		if seen[c.Name] {
			return false, stateErrorf(stateDuplicateColumn, "column %q specified more than once", c.Name)
		}
		seen[c.Name] = true
	}
	for i := range meta.Columns {
		meta.Columns[i].initTags()
	}
	if exists, err := s.viewExists(ctx, meta.Schema, meta.Name); err != nil {
		return false, err
	} else if exists {
		if ifNotExists {
			return false, nil
		}
		return false, stateErrorf(stateDuplicateTable, "%q.%q already exists as a view", displaySchema(meta.Schema), meta.Name)
	}
	key := metaKey(meta.Schema, meta.Name)
	exists := func() (bool, error) {
		if ifNotExists {
			return false, nil
		}
		return false, stateErrorf(stateDuplicateTable, "table %q.%q already exists", displaySchema(meta.Schema), meta.Name)
	}
	if n, err := s.redis(ctx).Exists(ctx, key, sequenceKey(meta.Schema, meta.Name), sqlIndexKey(meta.Schema, meta.Name)).Result(); err != nil {
		return false, wrapRedis(err, "failed to create table")
	} else if n > 0 {
		return exists()
	}

	// Reserve a key prefix and index name that no table has had (see
	// claimNames), and create the index. The metadata is written last, so
	// no statement sees the table before its keys are known and indexed.
	nm, err := s.claimNames(ctx, meta.Schema, meta.Name, meta.SnapshotAccessID)
	if err != nil {
		return false, err
	}
	meta.KeyPrefix, meta.IndexName, meta.PrefixGen = nm.prefix, nm.index, 0
	if s.snapshots {
		meta.SnapshotLineage = snapshotDataID(nm.prefix)
		meta.SnapshotAccessID = snapshotAccessID(nm.prefix)
	}
	deferred := deferSnapshotIndex(ctx, meta)
	created := false
	release := func() {
		bg := context.WithoutCancel(ctx)
		if created {
			_ = s.dropEmptyIndex(bg, meta.index())
		}
		pipe := s.redis(ctx).Pipeline()
		pipe.SRem(bg, prefixesKey, meta.KeyPrefix)
		pipe.SRem(bg, indexesKey, meta.IndexName)
		_, _ = pipe.Exec(bg)
	}
	if err := s.assignCatalogOIDs(ctx, meta); err != nil {
		release()
		return false, err
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		release()
		return false, errorf(adbc.StatusInternal, "failed to encode metadata: %v", err)
	}

	if !deferred {
		// The index name was free in the registry, so an index with that name is
		// left over from an interrupted CREATE/DROP and can be discarded
		// (claimNames skips names whose index isn't one, see foreignIndex).
		_ = s.dropEmptyIndex(ctx, meta.index())

		if err := s.searchDo(ctx, meta.index(), indexCreateArgs(meta)...).Err(); err != nil {
			release()
			return false, s.indexCreateError(ctx, err, "failed to create search index")
		}
		created = true
	}
	// The metadata, a fresh row id sequence and the registration, in one
	// transaction, unless the table was created meanwhile.
	won := false
	for attempt := 0; attempt < 20 && !won; attempt++ {
		err = watchRedis(ctx, s.redis(ctx), func(tx redisWatchTx) error {
			if n, err := tx.Exists(ctx, key, viewKey(meta.Schema, meta.Name), sequenceKey(meta.Schema, meta.Name), sqlIndexKey(meta.Schema, meta.Name)).Result(); err != nil || n > 0 {
				return err
			}
			_, err := tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
				p.Set(ctx, key, raw, 0)
				p.Del(ctx, seqKey(meta.Schema, meta.Name))
				p.SAdd(ctx, tablesKey(meta.Schema), meta.Name)
				if !isTempSchema(meta.Schema) {
					p.SAdd(ctx, schemasKey, meta.Schema)
				}
				return nil
			})
			won = err == nil
			return err
		}, key, viewKey(meta.Schema, meta.Name), sequenceKey(meta.Schema, meta.Name), sqlIndexKey(meta.Schema, meta.Name))
		if !errors.Is(err, goredis.TxFailedErr) {
			break
		}
	}
	if !won {
		release()
		if err != nil {
			return false, wrapRedis(err, "failed to create table")
		}
		return exists()
	}
	s.trackTemp(meta.Schema, meta.Name, true)
	return true, nil
}

// indexCreateArgs is the FT.CREATE command for a table's index: every
// indexed column, plus __rowid so all-NULL rows are still documents.
func indexCreateArgs(meta *tableMeta) []any {
	args := []any{"FT.CREATE", meta.index(), "ON", "HASH", "PREFIX", 1, meta.prefix(),
		"SKIPINITIALSCAN", "SCHEMA", rowIDField, "NUMERIC"}
	if !meta.PlainIndex {
		args = append(args, "SORTABLE")
	}
	if snapshotDataID(meta.prefix()) != "" {
		args = append(args, snapshotDeletedField, "NUMERIC")
	}
	if meta.SnapshotSourceKey {
		column := snapshotSourceKeyColumn()
		column.PlainIndex = meta.PlainIndex
		args = append(args, indexAttrArgs(column)...)
	}
	mirrors := keyTagMirrorBudget(meta)
	for _, c := range meta.Columns {
		if c.Indexed {
			c.PlainIndex = meta.PlainIndex
			_, eligible := keyTagAttr(c)
			mirror := eligible && mirrors > 0
			if mirror {
				mirrors--
			}
			if !meta.PlainIndex && ramKeyTagMirrored(meta) && snapshotDataID(meta.prefix()) != "" && arrowNullIndexField(c) {
				args = append(args, keyTagMirrorArgs([]any{c.field(), "NUMERIC", "INDEXMISSING", "SORTABLE"}, c, mirror)...)
			} else {
				args = append(args, indexAttrArgsMirror(c, mirror)...)
			}
		}
	}
	return args
}

// keyTagMirrorBudget is how many TAG key mirrors indexCreateArgs gives a new
// index of meta: the room flexIndexFieldBudget leaves after one attribute for
// __rowid, the deletion marker, the imported source key and each indexed
// column. It depends only on the table's columns, so every layout of a table
// (segments, compaction and rekey outputs) mirrors the same leading eligible
// integer columns, which keyTagIndexed requires before it uses a mirror.
func keyTagMirrorBudget(meta *tableMeta) int {
	if !meta.PlainIndex && !ramKeyTagMirrored(meta) {
		return 0
	}
	fields := 1 // __rowid
	if snapshotDataID(meta.prefix()) != "" {
		fields++
	}
	if meta.SnapshotSourceKey {
		fields++
	}
	for _, c := range meta.Columns {
		if c.Indexed {
			fields++
		}
	}
	return max(0, flexIndexFieldBudget-fields)
}

// ramKeyTagMirrored reports whether a new RAM index of meta gets TAG key
// mirrors: a managed table's layouts do, whose integer fields hold only the
// canonical decimal text the driver writes (encodeStored), also in managed
// copies of application HASHes. Live, unmanaged, adopted, key-row, foreign
// and application-index tables keep NUMERIC alone (keyTagIndexed uses no
// mirror of theirs either).
func ramKeyTagMirrored(meta *tableMeta) bool {
	return !meta.Live && !meta.Unmanaged && !meta.Adopted && !meta.KeyRows && !meta.Foreign && !meta.AppIndex
}

// truncation is one table that a TRUNCATE empties.
type truncation struct {
	meta  *tableMeta // as the statement read it
	names tableNames // the new key prefix and index name
	// attrs are the new index's attributes (field → definition).
	attrs   map[string]string
	created bool
	// An earlier FT.ALTER may still need its readiness wait after a retry.
	attrsPending bool
	// The names the table had when it switched, released then.
	oldPrefix, oldIndex string
}

// truncateTables empties tables, all of them or none. Each table moves to a
// key prefix and index name that no table has had (claimNames), as if it
// were dropped and created again with the same metadata:
//
//  1. Reserve the new names and create the new, empty index.
//  2. One transaction, for every table, points the metadata to the new
//     names and releases the old ones, as DROP TABLE does. The new prefix
//     has no rows, so the missing values and dropped-column cleanups go,
//     and with RESTART IDENTITY the row id counter starts again at 1.
//  3. FT.DROPINDEX … DD on the old index deletes the old rows.
//
// A statement that is still writing through the old metadata finds out as
// it does after DROP TABLE (sameKeys, checkKeys): it stops, deletes what it
// wrote, and fails, and what it still writes goes to a prefix that no table
// has. When TRUNCATE kept the prefix, such rows stayed in the table (some
// of them not indexed), and after RESTART IDENTITY new rows took their keys
// and were merged into them.
func (s *store) truncateTables(ctx context.Context, metas []*tableMeta, restartIdentity bool) error {
	ts := make([]*truncation, len(metas))
	for i, meta := range metas {
		if err := refuseAdopted(meta, "TRUNCATE"); err != nil {
			return err
		}
		if err := s.checkWritable(ctx, meta); err != nil {
			return err
		}
		ts[i] = &truncation{meta: meta}
	}
	// release gives back the new names, unless the switch has happened.
	release := func() {
		bg := context.WithoutCancel(ctx)
		for _, t := range ts {
			if t.created {
				_ = s.dropEmptyIndex(bg, t.names.index)
			}
			if t.names.prefix != "" {
				pipe := s.redis(ctx).Pipeline()
				pipe.SRem(bg, prefixesKey, t.names.prefix)
				pipe.SRem(bg, indexesKey, t.names.index)
				_, _ = pipe.Exec(bg)
			}
		}
	}
	for _, t := range ts {
		nm, err := s.claimNames(ctx, t.meta.Schema, t.meta.Name, t.meta.SnapshotAccessID)
		if err != nil {
			release()
			return err
		}
		t.names = nm
		next := *t.meta
		next.KeyPrefix, next.IndexName = nm.prefix, nm.index
		next.SnapshotSegments, next.SnapshotOverlay, next.SnapshotRows = nil, false, nil
		if !deferSnapshotIndex(ctx, &next) {
			// The index name was free in the registry, so an index with that
			// name is left over from an interrupted CREATE/DROP and can be
			// discarded (see foreignIndex).
			_ = s.dropEmptyIndex(ctx, nm.index)
			if err := s.searchDo(ctx, nm.index, indexCreateArgs(&next)...).Err(); err != nil {
				release()
				return s.indexCreateError(ctx, err, "failed to create search index")
			}
			t.created = true
		}
		t.attrs = map[string]string{}
		for _, c := range t.meta.Columns {
			if c.Indexed {
				t.attrs[c.field()] = fmt.Sprint(indexAttrArgs(c))
			}
		}
	}
	keys := make([]string, len(ts))
	for i, t := range ts {
		keys[i] = metaKey(t.meta.Schema, t.meta.Name)
	}
	var err error
	sent := false
	for attempt := 0; attempt < 20; attempt++ {
		sent = false
		err = watchRedis(ctx, s.redis(ctx), func(tx redisWatchTx) error {
			raws := make([][]byte, len(ts))
			for i, t := range ts {
				cur, err := s.getTableWith(ctx, tx, t.meta.Schema, t.meta.Name)
				if err != nil {
					return err
				}
				if err := movingErr(cur); err != nil {
					return err
				}
				if err := refuseAdopted(cur, "TRUNCATE"); err != nil {
					return err
				}
				if err := s.addIndexedColumns(ctx, t, cur); err != nil {
					return err
				}
				// cur may be a table created again since the statement read
				// it: then that one is emptied.
				t.oldPrefix, t.oldIndex = cur.prefix(), cur.index()
				cur.KeyPrefix, cur.IndexName, cur.PrefixGen = t.names.prefix, t.names.index, 0
				if s.snapshots {
					cur.SnapshotLineage = snapshotDataID(t.names.prefix)
				}
				for j := range cur.Columns {
					cur.Columns[j].Missing, cur.Columns[j].MissingThrough = "", 0
				}
				cur.PendingCleanup = nil
				cur.SnapshotSegments, cur.SnapshotOverlay, cur.SnapshotRows = nil, false, nil
				if raws[i], err = marshalMeta(cur); err != nil {
					return err
				}
			}
			sent = true
			_, err := tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
				for i, t := range ts {
					schema, name := t.meta.Schema, t.meta.Name
					p.Set(ctx, keys[i], raws[i], 0)
					if restartIdentity {
						p.Del(ctx, seqKey(schema, name))
					}
					p.SRem(ctx, prefixesKey, t.oldPrefix)
					p.SRem(ctx, indexesKey, t.oldIndex)
					if !isTempSchema(schema) {
						p.HIncrBy(ctx, releasedKey, t.oldPrefix, 1) // see rekey.go
					}
					p.SRem(ctx, cleanupKey, cleanupMember(schema, name))
				}
				return nil
			})
			return err
		}, keys...)
		if !errors.Is(err, goredis.TxFailedErr) {
			break
		}
	}
	if err != nil {
		// Nothing switched, unless EXEC was sent and its reply was lost: then
		// the new names may be in use, and are kept.
		if !sent || errors.Is(err, goredis.TxFailedErr) {
			release()
		}
		if errors.Is(err, goredis.TxFailedErr) {
			return errorf(adbc.StatusIO, "table %q.%q is being changed concurrently; try again",
				displaySchema(ts[0].meta.Schema), ts[0].meta.Name)
		}
		return wrapRedis(err, "failed to truncate table")
	}

	var first error
	for _, t := range ts {
		if s.snapshots && !snapshotOwns(ctx, t.oldPrefix) {
			continue
		}
		if err := s.dropOwnedIndex(ctx, t.oldIndex, t.oldPrefix, t.meta.PlainIndex); err != nil &&
			!isUnknownIndex(err) && first == nil {
			first = errorf(adbc.StatusIO, "table %q.%q is empty, but deleting its old rows failed: %v; they are left under the key prefix %q, which no table has any more",
				displaySchema(t.meta.Schema), t.meta.Name, err, t.oldPrefix)
		}
	}
	return first
}

// addIndexedColumns adds to a truncated table's new index the indexed
// columns that the table's current metadata has and the index doesn't: an
// ADD COLUMN that committed after TRUNCATE read the metadata added them to
// the old index only.
func (s *store) addIndexedColumns(ctx context.Context, t *truncation, cur *tableMeta) error {
	// The final snapshot index uses the complete committed schema.
	if s.snapshots {
		return nil
	}
	for _, c := range cur.Columns {
		if !c.Indexed {
			continue
		}
		def := fmt.Sprint(indexAttrArgs(c))
		have, ok := t.attrs[c.field()]
		if ok && have != def {
			// The table was dropped and created again with another type.
			return errorf(adbc.StatusIO, "table %q.%q was changed concurrently; try again", displaySchema(cur.Schema), cur.Name)
		}
		if ok {
			continue
		}
		if s.flex {
			// Flex cannot extend the empty replacement index. Retry with the
			// current schema before publishing a generation missing attributes.
			return errorf(adbc.StatusIO, "table schema changed during TRUNCATE; try again")
		}
		args := append([]any{"FT.ALTER", t.names.index, "SCHEMA", "ADD"}, indexAttrArgs(c)...)
		if err := s.searchDo(ctx, t.names.index, args...).Err(); err != nil {
			return wrapRedis(err, "failed to add a column to the new search index")
		}
		t.attrs[c.field()] = def
		t.attrsPending = true
	}
	// A retry may already have added these attributes while its earlier wait
	// was cancelled. Their presence alone does not establish readiness.
	if t.attrsPending {
		if err := s.awaitIndexReady(ctx, t.names.index); err != nil {
			return err
		}
		t.attrsPending = false
	}
	return nil
}

// testHookDropRead, when set by a test, runs once dropTable has read the
// table's metadata, before it drops the table's index.
var testHookDropRead func()

// testHookDropping, when set by a test, runs once dropTable has dropped the
// table's index, before it removes the metadata.
var testHookDropping func()

// dropTable removes the index, every row, and the table metadata. The
// metadata goes only if the table still has the keys whose index was
// dropped. Otherwise it starts again:
//
//   - Under the table's new name, if a plain RENAME TO renamed it meanwhile.
//     The rename kept the keys and the index, so the renamed table has lost
//     its index and rows: the DROP follows it rather than leave it without
//     them. (In Postgres, one of the two would wait for the other.)
//   - Under the same name otherwise: a TRUNCATE moved the table to new keys
//     meanwhile, so that the new index and key prefix don't outlive the
//     table.
func (s *store) dropTable(ctx context.Context, schema, table string, ifExists bool) error {
	if schema == pgCatalog {
		return virtualReadOnly(schema)
	}
	if schema == foreignSchema && !snapshotImporting(ctx) {
		meta, err := s.getTableMetadata(ctx, schema, table)
		if err != nil || !meta.Unmanaged {
			return virtualReadOnly(schema)
		}
	}
	name := table // as the statement names it
	// dropped is the table whose index this dropped last.
	var dropped *tableMeta
	for attempt := 0; attempt < 20; attempt++ {
		meta, err := s.getTableMetadata(ctx, schema, table)
		if err == nil && !meta.Unmanaged {
			err = s.validateSnapshotTable(ctx, meta)
		}
		var ae adbc.Error
		notFound := err != nil && asAdbc(err, &ae) && ae.Code == adbc.StatusNotFound
		if dropped != nil && (notFound || (err == nil && !meta.sameKeysAs(dropped))) {
			to, err := s.renamedTo(ctx, dropped)
			if err != nil {
				return err
			}
			if to != "" {
				table = to
				continue
			}
		}
		if notFound {
			if ifExists {
				return nil
			}
			return tableNotFound(schema, name)
		}
		if err != nil {
			return err
		}
		key := metaKey(schema, table)
		// DROP TABLE isn't refused while a re-key moves the table's rows (the
		// re-key then fails). One that its connection abandoned is rolled
		// back first, so that it doesn't outlive the table (see rekey.go).
		if meta.RekeyTo != "" {
			s.recoverStale(ctx, meta.prefix())
		}
		if testHookDropRead != nil {
			testHookDropRead()
		}
		// DD deletes every document the index knows about; an adopted
		// table's HASHes stay, and the application's index too (AppIndex).
		if !meta.AppIndex && (!s.snapshots || snapshotOwns(ctx, meta.prefix())) {
			drop := []any{"FT.DROPINDEX", meta.index(), "DD"}
			if meta.Adopted || s.flex {
				drop = drop[:2]
			}
			if err := s.searchDo(ctx, meta.index(), drop...).Err(); err != nil && !isUnknownIndex(err) {
				return wrapRedis(err, "failed to drop search index")
			}
		}
		if s.flex && !s.snapshots && !meta.Adopted {
			if err := s.deleteFlexRows(ctx, meta); err != nil {
				return err
			}
		}
		dropped = meta
		if testHookDropping != nil {
			testHookDropping()
		}
		err = watchRedis(ctx, s.redis(ctx), func(tx redisWatchTx) error {
			raw, err := tx.Get(ctx, key).Result()
			if err != nil && !errors.Is(err, goredis.Nil) {
				return err
			}
			if !sameKeys(meta, raw) {
				return goredis.TxFailedErr // read it again
			}
			_, err = tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
				p.Del(ctx, key, seqKey(schema, table))
				for _, idx := range meta.NamedIndexes {
					p.Del(ctx, sqlIndexKey(schema, idx.Name))
				}
				p.SRem(ctx, tablesKey(schema), table)
				p.SRem(ctx, prefixesKey, meta.prefix())
				p.SRem(ctx, indexesKey, meta.index())
				if !s.snapshots && !isTempSchema(schema) {
					p.HIncrBy(ctx, releasedKey, meta.prefix(), 1) // see rekey.go
				}
				p.SRem(ctx, cleanupKey, cleanupMember(schema, table))
				if meta.Adopted {
					p.SRem(ctx, adoptedKey, meta.prefix())
					p.SAdd(ctx, droppedAdoptedKey, meta.prefix())
				}
				return nil
			})
			return err
		}, key)
		if errors.Is(err, goredis.TxFailedErr) {
			continue
		}
		if err != nil {
			return wrapRedis(err, "failed to drop table")
		}
		s.trackTemp(schema, table, false)
		return s.dropOwnedSequences(ctx, schema, table, tableOID(meta))
	}
	return errorf(adbc.StatusIO, "table %q.%q is being changed concurrently; try again", displaySchema(schema), name)
}

// sameKeysAs reports whether two metadata of a table, under any names, have
// the same key prefix and generation.
func (t *tableMeta) sameKeysAs(o *tableMeta) bool {
	return t.prefix() == o.prefix() && t.PrefixGen == o.PrefixGen
}

// renamedTo returns the name that a plain RENAME TO gave a table since meta
// was read: the table of meta's schema that has meta's key prefix and
// generation, which a rename keeps. It returns "" if none does, as when the
// prefix was released (by DROP TABLE, TRUNCATE or a re-keying rename).
func (s *store) renamedTo(ctx context.Context, meta *tableMeta) (string, error) {
	pipe := s.redis(ctx).Pipeline()
	kept := pipe.SIsMember(ctx, prefixesKey, meta.prefix())
	listed := scanSet(ctx, s.redis(ctx), tablesKey(meta.Schema))
	if err := listed.Err(); err != nil {
		return "", err
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return "", wrapRedis(err, "failed to drop table")
	}
	if !s.snapshots && !kept.Val() {
		return "", nil
	}
	names := listed.Val()
	pipe = s.redis(ctx).Pipeline()
	raws := make([]*goredis.StringCmd, len(names))
	for i, n := range names {
		raws[i] = pipe.Get(ctx, metaKey(meta.Schema, n))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, goredis.Nil) {
		return "", wrapRedis(err, "failed to drop table")
	}
	for i, n := range names {
		var cur tableMeta
		if json.Unmarshal([]byte(raws[i].Val()), &cur) == nil && cur.Name == n && cur.sameKeysAs(meta) {
			return n, nil
		}
	}
	return "", nil
}

func isUnknownIndex(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown index") || strings.Contains(msg, "no such index") ||
		strings.Contains(msg, "not found") || strings.Contains(msg, "search_index_not_found")
}

func (s *store) listSchemas(ctx context.Context) ([]string, error) {
	members, err := scanSet(ctx, s.redis(ctx), schemasKey).Result()
	if err != nil {
		return nil, wrapRedis(err, "failed to list schemas")
	}
	// Temporary schemas are never registered; skip them all the same.
	members = slices.DeleteFunc(members, func(schema string) bool {
		return reservedSchema(schema) || schema == foreignSchema && !s.foreignIndexes
	})
	// Named live schemas are ordinary members of the schema set. Listing them
	// never reads the live name map, which restricted SQL readers cannot read;
	// without live_tables they simply list no tables.
	for _, schema := range []string{defaultSchema, managedSchema, unmanagedSchema} {
		if !slices.Contains(members, schema) {
			members = append(members, schema)
		}
	}
	if s.liveTables && !slices.Contains(members, liveSchema) {
		members = append(members, liveSchema)
	}
	if s.foreignIndexes && !slices.Contains(members, foreignSchema) {
		members = append(members, foreignSchema)
	}
	slices.Sort(members)
	return members, nil
}

func (s *store) schemaExists(ctx context.Context, schema string) (bool, error) {
	if schema == liveSchema && s.liveTables {
		return true, nil
	}
	if schema == foreignSchema {
		return s.foreignIndexes, nil
	}
	if isBuiltinManagedSchema(schema) {
		return true, nil
	}
	if reservedSchema(schema) {
		return false, nil
	}
	ok, err := s.redis(ctx).SIsMember(ctx, schemasKey, schema).Result()
	if err != nil {
		return false, wrapRedis(err, "failed to check schema")
	}
	return ok, nil
}

func (s *store) createSchema(ctx context.Context, schema string, ifNotExists bool) error {
	// As in PostgreSQL, the reserved prefix is checked before an existing
	// schema, so IF NOT EXISTS does not accept pg_catalog, pg_temp or a pg_
	// schema that an earlier release created.
	if err := refuseSystemSchemaName(schema); err != nil {
		return err
	}
	if schema == foreignSchema || schema == liveSchema {
		return virtualReadOnly(schema)
	}
	if schema == "" {
		return errorf(adbc.StatusInvalidArgument, "schema name must not be empty")
	}
	if isInfoSchema(schema) {
		if ifNotExists {
			return nil
		}
		return stateErrorf(stateDuplicateSchema, "schema %q already exists", displaySchema(schema))
	}
	if live, err := s.isLiveSchemaName(ctx, schema); err != nil {
		return err
	} else if live {
		if ifNotExists {
			return nil
		}
		return stateErrorf(stateDuplicateSchema, "schema %q already exists", displaySchema(schema))
	}
	n, err := once(ctx, s.redis(ctx), "SADD", schemasKey, schema).Int64()
	if err != nil {
		return wrapRedis(err, "failed to create schema")
	}
	if (n == 0 || isBuiltinManagedSchema(schema)) && !ifNotExists {
		return stateErrorf(stateDuplicateSchema, "schema %q already exists", displaySchema(schema))
	}
	return s.ensureNamespaceOID(ctx, schema)
}

// dropSchema drops an empty schema or, with cascade, its views and tables
// first. Views are dropped before tables; views in other schemas that read
// these tables are not dropped (dependencies aren't tracked).
func (s *store) dropSchema(ctx context.Context, schema string, ifExists, cascade bool) error {
	if schema == foreignSchema || schema == pgCatalog || schema == liveSchema && s.liveTables {
		return virtualReadOnly(schema)
	}
	exists, err := s.schemaExists(ctx, schema)
	if err != nil {
		return err
	}
	if !exists {
		if ifExists {
			return nil
		}
		return stateErrorf(stateUndefinedSchema, "schema %q does not exist", displaySchema(schema))
	}
	if live, err := s.isLiveSchemaName(ctx, schema); err != nil {
		return err
	} else if live {
		return errorf(adbc.StatusInvalidState, "schema %q holds live tables; drop it with %s=true (source HASHes are kept)", displaySchema(schema), OptionStringLiveTables)
	}
	tables, err := s.listTables(ctx, schema)
	if err != nil {
		return err
	}
	views, err := s.listViews(ctx, schema)
	if err != nil {
		return err
	}
	sequences, err := scanSet(ctx, s.redis(ctx), sequencesKey(schema)).Result()
	if err != nil {
		return err
	}
	if len(sequences) > 0 && !cascade {
		return stateErrorf("2BP01", "schema %q is not empty; use CASCADE", displaySchema(schema))
	}
	if len(tables)+len(views) > 0 {
		if !cascade {
			return errorf(adbc.StatusInvalidState,
				"schema %q is not empty (%d tables, %d views); use DROP SCHEMA … CASCADE to drop them too",
				displaySchema(schema), len(tables), len(views))
		}
		for _, v := range views {
			if err := s.dropView(ctx, schema, v, true); err != nil {
				return err
			}
		}
		for _, t := range tables {
			if err := s.dropTable(ctx, schema, t, true); err != nil {
				return err
			}
		}
	}
	for _, name := range sequences {
		if err := s.redis(ctx).Del(ctx, sequenceKey(schema, name)).Err(); err != nil {
			return err
		}
	}
	if err := s.redis(ctx).Del(ctx, sequencesKey(schema)).Err(); err != nil {
		return err
	}
	if err := s.redis(ctx).SRem(ctx, schemasKey, schema).Err(); err != nil {
		return wrapRedis(err, "failed to drop schema")
	}
	if err := s.redis(ctx).Del(ctx, namespaceOIDKey(schema)).Err(); err != nil {
		return wrapRedis(err, "failed to drop namespace OID")
	}
	return nil
}

func (s *store) listTables(ctx context.Context, schema string) ([]string, error) {
	if ref, ok, err := s.liveRefFor(ctx, schema); err != nil {
		return nil, err
	} else if ok {
		// Live registrations are application state outside the pinned managed
		// generation, so a shared read view lists none of them.
		if sharedSnapshotScope(ctx) {
			return nil, nil
		}
		return s.liveNames(ctx, ref)
	}
	if schema == foreignSchema && !s.snapshots {
		return s.foreignNames(ctx)
	}
	members, err := scanSet(ctx, s.redis(ctx), tablesKey(schema)).Result()
	if err != nil {
		return nil, wrapRedis(err, "failed to list tables")
	}
	slices.Sort(members)
	return members, nil
}

// insertRows writes rows (values ordered like meta.Columns and already
// coerced to the column types) as HASHes, returning the number written.
func (s *store) insertRows(ctx context.Context, meta *tableMeta, rows [][]Value) (int64, error) {
	a, err := s.allocRows(ctx, meta, rows)
	if err != nil {
		return 0, err
	}
	return s.writeRows(ctx, meta, a, rows)
}

// rowAlloc describes rows allocated by allocRows: their row ids are first,
// first+1, …, and added holds the fields (name, value, …) of the missing
// values they must be written with (see addedMissing).
type rowAlloc struct {
	first      int64
	added      []any
	sourceKeys []Value // import-only provenance, separate from physical row IDs
}

// allocRows checks rows to be inserted against NOT NULL and allocates their
// row ids. Ids allocated for rows that are then not written are not reused.
func (s *store) allocRows(ctx context.Context, meta *tableMeta, rows [][]Value) (rowAlloc, error) {
	if len(rows) == 0 {
		return rowAlloc{}, nil
	}
	if meta.Adopted {
		if err := s.prepareKeyRows(ctx, meta, rows); err != nil {
			return rowAlloc{}, err
		}
		return rowAlloc{}, nil
	}
	for _, row := range rows {
		for i, c := range meta.Columns {
			if row[i].Null && !c.Nullable {
				return rowAlloc{}, notNullErr(c.Name, meta.Name)
			}
		}
	}
	if err := s.checkWritable(ctx, meta); err != nil {
		return rowAlloc{}, err
	}
	// The row ids are allocated in one transaction with a read of the
	// metadata, which shows columns that ADD COLUMN … DEFAULT added since
	// meta was read: these rows get their missing values (see defaults.go).
	var last int64
	var currentMetadata string
	if scope := snapshotOf(ctx); scope != nil && scope.write && scope.pin != nil && scope.pin.appendTarget != nil {
		var err error
		last, err = s.allocateSnapshotAppendRows(ctx, meta, len(rows))
		if err != nil {
			return rowAlloc{}, err
		}
		tx := s.redis(ctx).TxPipeline()
		tx.Set(ctx, seqKey(meta.Schema, meta.Name), last, 0)
		cur := tx.Get(ctx, metaKey(meta.Schema, meta.Name))
		if _, err := tx.Exec(ctx); err != nil {
			return rowAlloc{}, wrapRedis(err, "failed to record private append row ids")
		}
		currentMetadata = cur.Val()
	} else if s.flex && !s.snapshots {
		var err error
		last, currentMetadata, err = s.allocateFlexRowIDs(ctx, meta, len(rows))
		if err != nil {
			return rowAlloc{}, err
		}
	} else {
		tx := s.redis(ctx).TxPipeline()
		incr := tx.IncrBy(ctx, seqKey(meta.Schema, meta.Name), int64(len(rows)))
		cur := tx.Get(ctx, metaKey(meta.Schema, meta.Name))
		if _, err := tx.Exec(ctx); err != nil && !errors.Is(err, goredis.Nil) {
			var native interface {
				error
				RedisError()
			}
			if s.flex && errors.As(err, &native) && strings.Contains(native.Error(), "ADBC_FLEX_ROW_ID_LIMIT") {
				return rowAlloc{}, flexUnsupported("row IDs beyond 2^53")
			}
			return rowAlloc{}, wrapRedis(err, "failed to allocate row ids")
		}
		var err error
		last, err = incr.Result()
		if err != nil {
			return rowAlloc{}, wrapRedis(err, "failed to allocate row ids")
		}
		currentMetadata = cur.Val()
	}
	if !sameKeys(meta, currentMetadata) {
		// The table was dropped, renamed or created again since meta was
		// read, so these ids are not from its sequence: write nothing.
		if err := s.checkKeys(ctx, meta, true); err != nil {
			return rowAlloc{}, err
		}
		return rowAlloc{}, writeMovedErr(meta)
	}
	if err := notNullSince(meta, currentMetadata, rows); err != nil {
		return rowAlloc{}, err
	}
	return rowAlloc{first: last - int64(len(rows)) + 1, added: addedMissing(meta, currentMetadata)}, nil
}

// notNullSince checks rows to be inserted with meta against the NOT NULL
// constraints that the table's current metadata (raw JSON) has and meta
// doesn't: those of an ALTER TABLE … SET NOT NULL or ADD COLUMN … NOT NULL
// that committed after meta was read. The rows know nothing about a column
// added since, so unless it has a missing value (see addedMissing), they
// would have none.
func notNullSince(meta *tableMeta, raw string, rows [][]Value) error {
	if !strings.Contains(raw, `"nullable":false`) {
		return nil // the common case, without decoding the metadata
	}
	var cur tableMeta
	if json.Unmarshal([]byte(raw), &cur) != nil {
		return nil
	}
	for _, c := range cur.Columns {
		if c.Nullable {
			continue
		}
		i := slices.IndexFunc(meta.Columns, func(k columnMeta) bool { return k.field() == c.field() })
		switch {
		case i < 0 && c.MissingThrough == 0:
			return errorf(adbc.StatusIO, "table %q changed concurrently; try again", meta.Name)
		case i >= 0 && meta.Columns[i].Nullable:
			for _, row := range rows {
				if row[i].Null {
					return notNullErr(c.Name, meta.Name)
				}
			}
		}
	}
	return nil
}

// sameKeys reports whether raw, the current metadata under meta's name, is
// still meta's table: it has the same key prefix and generation.
func sameKeys(meta *tableMeta, raw string) bool {
	if raw == "" {
		return false
	}
	// The common case, without decoding the metadata: it has meta's prefix
	// and, like meta, no generation. JSON escapes the quotes inside string
	// values, so neither field name can match inside one.
	if meta.KeyPrefix != "" && meta.PrefixGen == 0 && !strings.Contains(raw, `"prefix_gen":`) {
		if enc, err := json.Marshal(meta.KeyPrefix); err == nil && strings.Contains(raw, `"key_prefix":`+string(enc)) {
			return true
		}
	}
	var cur struct {
		KeyPrefix string `json:"key_prefix"`
		PrefixGen int64  `json:"prefix_gen"`
	}
	if json.Unmarshal([]byte(raw), &cur) != nil {
		return false
	}
	prefix := cur.KeyPrefix
	if prefix == "" {
		prefix = rowPrefix(meta.Schema, meta.Name)
	}
	return prefix == meta.prefix() && cur.PrefixGen == meta.PrefixGen
}

// testHookRowsWritten, when set by a test, runs after acknowledged row writes.
// Native INSERT reports each atomic batch; native replacements/tombstones report
// each bounded image group. Legacy paths report each pipeline. The count is the
// number of rows written (set or deleted) so far.
var testHookRowsWritten func(meta *tableMeta, written int)

// writeRows writes rows allocated by allocRows as HASHes. A write of more
// than one pipeline checks between pipelines, once rekeyFence has passed
// since the table's keys were last checked, and always at the end, that the
// table still has its keys (checkKeys): if it was dropped or its rows moved
// meanwhile, the statement stops, deletes the rows it wrote, and fails.
func (s *store) writeRows(ctx context.Context, meta *tableMeta, a rowAlloc, rows [][]Value) (int64, error) {
	if meta.Adopted {
		return s.writeKeyRows(ctx, meta, rows)
	}
	if err := s.raiseNeeds(ctx, meta, rowNeeds(meta, rows)); err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	prefix := meta.prefix()
	// Box each stable field name once per batch; copying the interface into
	// each HASH command avoids one allocation per column per row.
	fieldNames := make([]any, len(meta.Columns))
	for i, c := range meta.Columns {
		fieldNames[i] = c.field()
	}
	meta.wrote.ranges = append(meta.wrote.ranges, [2]int64{a.first, int64(len(rows))})
	if scope := snapshotOf(ctx); scope != nil && scope.write {
		return s.writeSnapshotRows(ctx, meta, a, rows, fieldNames)
	}
	for start := 0; start < len(rows); start += pipelineChunk {
		if start > 0 {
			if err := s.checkWritten(ctx, meta); err != nil {
				return 0, err
			}
		}
		end := min(start+pipelineChunk, len(rows))
		pipe := s.redis(ctx).Pipeline()
		for r := start; r < end; r++ {
			id := strconv.FormatInt(a.first+int64(r), 10)
			fields := make([]any, 0, 2+2*len(meta.Columns)+len(a.added))
			fields = append(fields, rowIDField, id)
			if meta.SnapshotSourceKey && len(a.sourceKeys) > 0 && !a.sourceKeys[r].Null {
				fields = append(fields, snapshotSourceKeyField, a.sourceKeys[r].S)
			}
			for i := range meta.Columns {
				if v := rows[r][i]; !v.Null {
					fields = append(fields, fieldNames[i], encodeStored(v))
				}
			}
			fields = append(fields, a.added...)
			pipe.HSet(ctx, prefix+id, fields...)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return 0, wrapRedis(err, "failed to write rows")
		}
		if testHookRowsWritten != nil {
			testHookRowsWritten(meta, end)
		}
	}
	check := s.checkWritten
	if len(rows) > pipelineChunk {
		check = func(ctx context.Context, meta *tableMeta) error { return s.checkKeys(ctx, meta, true) }
	}
	if err := check(ctx, meta); err != nil {
		return 0, err
	}
	return int64(len(rows)), nil
}

// rowLog lists the keys a statement wrote through a table's metadata: the
// row ids it inserted (first id, count) and the rows it set fields of.
type rowLog struct {
	ranges [][2]int64
	keys   []string
}

// discardWritten deletes the keys a statement wrote under a table's key
// prefix once no table has that prefix (checkKeys): its table was dropped
// or its rows moved while the statement was writing, so these keys either
// were deleted with the table or are left over, and no table can take the
// prefix again (see claimNames). It is best effort: redis-adbc sweep
// deletes the keys left behind (see sweep.go).
func (s *store) discardWritten(ctx context.Context, meta *tableMeta) {
	log := meta.wrote
	meta.wrote = rowLog{}
	if meta.Adopted {
		return // the keys are the application's
	}
	prefix := meta.prefix()
	ctx = context.WithoutCancel(ctx)
	pipe := s.redis(ctx).Pipeline()
	flush := func(force bool) bool {
		if pipe.Len() == 0 || (!force && pipe.Len() < pipelineChunk) {
			return true
		}
		_, err := pipe.Exec(ctx)
		pipe = s.redis(ctx).Pipeline()
		return err == nil
	}
	for _, r := range log.ranges {
		for id := r[0]; id < r[0]+r[1]; id++ {
			pipe.Del(ctx, prefix+strconv.FormatInt(id, 10))
			if !flush(false) {
				return
			}
		}
	}
	for _, k := range log.keys {
		pipe.Del(ctx, k)
		if !flush(false) {
			return
		}
	}
	flush(true)
}

// fetchRows reads the given fields of each row HASH with pipelined HMGET.
// Rows that no longer exist (deleted since the index lookup) are returned as
// nil maps.
func (s *store) fetchRows(ctx context.Context, keys []string, fields []string) ([]aggRow, error) {
	return s.fetchRowsChunk(ctx, keys, fields, pipelineChunk)
}

func (s *store) fetchRowsChunk(ctx context.Context, keys []string, fields []string, chunk int) ([]aggRow, error) {
	fields = append([]string{rowIDField}, fields...)
	if s.arrowHashConnection(ctx, keys) != nil {
		chunk = max(chunk, arrowHashPipelinePages*arrowHashScanRows)
	}
	out := make([]aggRow, len(keys))
	for start := 0; start < len(keys); start += chunk {
		end := min(start+chunk, len(keys))
		values, err := s.fetchHashValues(ctx, keys[start:end], fields)
		if err != nil {
			return nil, err
		}
		for i, vals := range values {
			out[start+i] = hashValueRow(fields, vals)
		}
	}
	return out, nil
}

// hashValueRow is an HMGET reply whose first field is rowIDField, or nil when
// there was no reply or the row vanished (its row ID is absent).
func hashValueRow(fields []string, vals []any) aggRow {
	if vals == nil || vals[0] == nil {
		return nil
	}
	return hashReplyRow(fields, vals)
}

// fetchHashCommands queues independent HMGET commands. Both map and positional
// readers share Cluster routing, retries, existence fields and bounded batches.
func (s *store) fetchHashCommands(ctx context.Context, keys []string, fields []string) ([]*goredis.SliceCmd, error) {
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	pipe := s.redis(ctx).Pipeline()
	cmds := queueHashFetchCommands(ctx, pipe, keys, fields)
	if _, err := pipe.Exec(ctx); err != nil && err != goredis.Nil {
		return nil, wrapRedis(err, "failed to read rows")
	}
	return cmds, nil
}

func queueHashFetchCommands(ctx context.Context, pipe goredis.Pipeliner, keys, fields []string) []*goredis.SliceCmd {
	// Box immutable field names once per batch. Each command still owns fresh
	// argument slots so hooks, routing, retries and replies remain independent.
	boxed := make([]any, len(fields))
	for i, field := range fields {
		boxed[i] = field
	}
	cmds := make([]*goredis.SliceCmd, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			cmds = append(cmds, nil)
			continue
		}
		args := make([]any, 2+len(boxed))
		args[0], args[1] = "hmget", key
		copy(args[2:], boxed)
		cmd := goredis.NewSliceCmd(ctx, args...)
		_ = pipe.Process(ctx, cmd) // same queuing path used by HMGet
		cmds = append(cmds, cmd)
	}
	return cmds
}

func (s *store) serverVersion(ctx context.Context) (string, error) {
	info, err := s.redis(ctx).Info(ctx, "server").Result()
	if err != nil {
		return "", wrapRedis(err, "failed to query server info")
	}
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "redis_version:"); ok {
			return v, nil
		}
	}
	return "unknown", nil
}

// isBuiltinManagedSchema includes the legacy namespace without moving its data.
func isBuiltinManagedSchema(schema string) bool {
	return schema == defaultSchema || schema == managedSchema || schema == unmanagedSchema
}
