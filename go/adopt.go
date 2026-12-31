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

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// HashAdoptOptions selects the HASHes that AdoptHashes adopts, and the
// table they become.
type HashAdoptOptions struct {
	operation *snapshotOperationRequest
	// Mode is managed (the default) or unmanaged. Unmanaged tables read and
	// write source HASHes through an existing application-owned Search index.
	Mode string
	// Encodings overrides inferred storage encodings (column -> text/native).
	Encodings map[string]string
	Prefix    string
	// Schema and Table name the table (by default the database's schema,
	// and a name made from the prefix).
	Schema, Table string
	// Types selects decoded source column types; every value must be readable
	// in its inferred or explicitly selected source storage encoding.
	Types map[string]string
	// Renames gives fields other column names (field → column).
	Renames map[string]string
	// IndexColumns selects columns in the private managed index (nil: every
	// eligible column), independently of an application's source index.
	IndexColumns []string
	// TrustStrings is retained for historical in-place plans. Managed copies
	// validate source values and build their own native index.
	TrustStrings bool
	// Index names the application's index used during capture; by default
	// adopt picks one that can serve, if any (see appindex.go). OwnIndex
	// captures HASHes directly. Every managed copy owns a private index.
	Index    string
	OwnIndex bool
	// Apply does it; otherwise AdoptHashes only checks and plans.
	Apply bool
	// Progress, if set, is told what is happening.
	Progress func(string)
}

// HashAdoption is what AdoptHashes found, planned and did.
type HashAdoption struct {
	// ManagedCopy distinguishes explicit-refresh copies from live unmanaged registrations.
	ManagedCopy bool `json:"managed_copy,omitempty"`
	// Report has the collection, the columns (SourceType) and the
	// ChecklistSQLInPlace checklist.
	Report *HashReport `json:"report"`
	Table  string      `json:"table"`
	// Index names an unmanaged table's application index. Managed copies discover
	// their current private index through information_schema.tables.
	Index string `json:"index,omitempty"`
	// SourceIndex is used only while capturing a managed copy. SQL reads its
	// private managed index, independently of this application's index.
	SourceIndex string `json:"source_index,omitempty"`
	// Steps are what adopt does (or did, when Applied).
	Steps   []string `json:"steps,omitempty"`
	Applied bool     `json:"applied"`
	// AlreadyAdopted is set when the HASHes are the adopted table already:
	// there is nothing to do (the Report's checklist says whether the
	// driver reads it).
	AlreadyAdopted bool `json:"already_adopted,omitempty"`
	// AppIndex is set when the table reads its rows through the
	// application's index (Index), rather than one adopt creates.
	AppIndex bool `json:"app_index,omitempty"`
}

// AdoptHashes defaults to importing HASHes under o.Prefix into an immutable
// managed copy. Mode "unmanaged" registers live source HASHes through an existing
// application index instead. Repeating Apply refreshes the copy or registration;
// source HASHes and indexes stay application-owned. Without o.Apply, it reads them,
// checks, and says what it would do. Copy or publication failures return the
// completed plan alongside the error. Applied reports acknowledged publication;
// a publication error can still require resolving an uncertain outcome.
// The options are the driver's database options.
func AdoptHashes(ctx context.Context, options map[string]string, o HashAdoptOptions) (_ *HashAdoption, err error) {
	// A stopped caller is CANCELLED/TIMEOUT with SQLSTATE 57014.
	defer func() { err = callerStopped(err, "hash adoption stopped") }()
	_, schemaExplicit := options[OptionStringDefaultSchema]
	options = managedDatabaseOptions(options)
	if o.Mode == "unmanaged" && !schemaExplicit {
		options[OptionStringDefaultSchema] = unmanagedSchema
	}
	if _, err := parseTableMode(o.Mode); err != nil {
		return nil, err
	}
	if o.Prefix == "" {
		return nil, errorf(adbc.StatusInvalidArgument, "a key prefix is required")
	}
	if o.Index != "" && o.OwnIndex {
		return nil, errorf(adbc.StatusInvalidArgument, "-index reads the rows through the application's index, and -own-index creates one: pick one")
	}
	c, err := dialHashes(ctx, options)
	if err != nil {
		return nil, err
	}
	defer c.close(ctx)
	progress := o.Progress
	if progress == nil {
		progress = func(string) {}
	}
	a := &adopter{c: c, o: o, progress: progress, res: &HashAdoption{Report: &HashReport{Prefix: o.Prefix}}}
	ctx = c.context(ctx)
	if o.Mode == "unmanaged" {
		return a.unmanagedAdopt(ctx)
	}
	if timeout := c.db.statementTimeout; timeout != nil {
		ctx = context.WithValue(ctx, statementTimeoutKey{}, *timeout)
	}
	return a.snapshotAdopt(ctx)
}

type adopter struct {
	c        *hashConn
	o        HashAdoptOptions
	progress func(string)
	res      *HashAdoption
	schema   string
	table    string
	index    string
	cols     []*guessedColumn
	stats    keyStats
	// app is the application's index the table reads its rows through,
	// or nil.
	app *searchIndex
}

// read counts every HASH key, and guesses the columns from every HASH that
// will be a row (isRowKey).
func (a *adopter) read(ctx context.Context) error {
	c, o, r := a.c, a.o, a.res.Report
	gopts := guessOptions{types: o.Types, renames: o.Renames, encodings: o.Encodings}
	gs, err := newGuesserFor(gopts)
	if err != nil {
		return err
	}
	ks, err := c.scanKeys(ctx, o.Prefix, "hash")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	last := time.Now()
	for {
		page, done, err := ks.next(ctx)
		if err != nil {
			return err
		}
		keys := page[:0:0]
		for _, k := range page {
			if !seen[k] {
				seen[k] = true
				if a.stats.add(k, o.Prefix) {
					keys = append(keys, k)
				}
			}
		}
		rows, err := c.readHashes(ctx, keys)
		if err != nil {
			return err
		}
		for _, row := range rows {
			gs.add(row)
		}
		if time.Since(last) > 5*time.Second {
			a.progress(fmt.Sprintf("read %d HASHes", a.stats.keys))
			last = time.Now()
		}
		if done {
			break
		}
	}
	r.Keys, r.Sampled = a.stats.keys, gs.rows
	cols, skipped, err := gs.columns(gopts)
	if err != nil {
		return err
	}
	a.cols, r.Skipped = cols, skipped
	for _, col := range cols {
		r.Columns = append(r.Columns, HashColumn{Name: col.name, Field: col.field, Type: col.t.SQLName(), Encoding: col.encoding,
			SourceType: col.inPlace.SQLName(), Present: col.guess.present, Notes: col.notes})
	}
	return nil
}

// plan is the table's metadata, and the steps adopting takes.
func (a *adopter) plan() (*tableMeta, error) {
	o := a.o
	meta := &tableMeta{Schema: a.schema, Name: a.table, KeyPrefix: o.Prefix, IndexName: a.index, Adopted: true, KeyRows: true}
	only := map[string]bool{}
	for _, name := range o.IndexColumns {
		only[name] = true
	}
	n := 0
	for _, col := range a.cols {
		cm := columnMeta{Name: col.name, Type: col.inPlace, Nullable: true, Encoding: col.encoding}
		if cm.Encoding == "text" {
			cm.TextFormat = col.guess.format
		}
		if col.field != col.name {
			cm.Field = col.field
		}
		want := cm.Encoding != "text" && cm.Type.Alias != "uuid" && indexable(cm.Type) && simpleName(cm.field()) && (o.IndexColumns == nil || only[col.name])
		cm.Indexed = want && n < maxIndexed
		if cm.Indexed {
			n++
			if cm.Type.Kind == KindString {
				// Only "truncated" stays right whatever the application
				// writes later (tags.go).
				cm.TagsChecked = true
				cm.TagValues = tagsTruncated
				if o.TrustStrings {
					cm.TagValues = col.guess.tagLevel
				}
			}
		}
		meta.Columns = append(meta.Columns, cm)
	}
	for name := range only {
		if _, ok := meta.resolve(name); !ok {
			return nil, errorf(adbc.StatusInvalidArgument, "-index-columns: there is no column %q", name)
		}
	}
	if len(meta.Columns) == 0 {
		return nil, errorf(adbc.StatusInvalidArgument, "the HASHes under %q have no field that can be a column", o.Prefix)
	}
	if a.app != nil {
		if o.IndexColumns != nil {
			return nil, errorf(adbc.StatusInvalidArgument, "-index-columns picks the columns of the index adopt creates, and adopt reads the rows through the application's index %s: add -own-index", a.index)
		}
		meta.AppIndex = true
		applyAppAttrs(meta, a.app.attrs)
		a.res.Steps = []string{
			fmt.Sprintf("reserve the key prefix %s (%s, %s)", o.Prefix, prefixesKey, adoptedKey),
			fmt.Sprintf("read the rows through the application's index %s, which adopt doesn't change", a.index),
			fmt.Sprintf("check that %s has indexed the %s under %s, and had no indexing failures", a.index,
				plural(a.stats.keys, "HASH", "HASHes"), o.Prefix),
			fmt.Sprintf("SET %s (the table's metadata), SADD %s %s", metaKey(a.schema, a.table), tablesKey(a.schema), a.table),
		}
		return meta, nil
	}
	a.res.Steps = []string{
		fmt.Sprintf("reserve the key prefix %s and the index name %s (%s, %s, %s)", o.Prefix, a.index, prefixesKey, adoptedKey, indexesKey),
		strings.Join(argText(adoptIndexArgs(meta)), " "),
		fmt.Sprintf("wait until the index has indexed the %s, and check that it had no indexing failures",
			plural(a.stats.rows, "HASH", "HASHes")),
		fmt.Sprintf("SET %s (the table's metadata), SADD %s %s", metaKey(a.schema, a.table), tablesKey(a.schema), a.table),
	}
	return meta, nil
}

// adoptIndexArgs is the FT.CREATE of an adopted table's index: the
// driver's, over existing keys (no SKIPINITIALSCAN), only for the HASHes
// that are rows (rowKeyFilter), and with the fields that would set a
// document's language, score or payload renamed to ones no application
// uses. Its __rowid attribute is in no HASH (see inplace.go).
func adoptIndexArgs(meta *tableMeta) []any {
	args := []any{"FT.CREATE", meta.index(), "ON", "HASH", "PREFIX", 1, meta.prefix(),
		"FILTER", rowKeyFilter(meta.prefix()),
		"LANGUAGE_FIELD", "__adbc_language", "SCORE_FIELD", "__adbc_score", "PAYLOAD_FIELD", "__adbc_payload",
		"SCHEMA", rowIDField, "NUMERIC"}
	for _, c := range meta.Columns {
		if c.Indexed {
			args = append(args, indexAttrArgs(c)...)
		}
	}
	return args
}

// argText renders a command's arguments for reading.
func argText(args []any) []string {
	out := make([]string, len(args))
	for i, a := range args {
		s := fmt.Sprint(a)
		if s == tagSeparator {
			s = `"\x1f"`
		} else if strings.ContainsAny(s, " ()@") {
			s = strconv.Quote(s)
		}
		out[i] = s
	}
	return out
}

// waitIndexed waits until the index (the new one, or the application's) has
// indexed every existing HASH, and fails if it couldn't index some (a value
// that a NUMERIC attribute can't hold, written since the HASHes were read),
// or if the application's index can't serve anymore.
func (a *adopter) waitIndexed(ctx context.Context) error {
	last := time.Now()
	for {
		reply, err := a.c.st.searchDo(ctx, a.index, "FT.INFO", a.index).Result()
		if err != nil {
			return wrapRedis(err, "failed to read the search index")
		}
		info := indexInfoOf(reply)
		if why := appIndexProblem(info, a.o.Prefix); a.app != nil && why != "" {
			return errorf(adbc.StatusInvalidState, "the application's index %s changed while adopt ran, and can't serve anymore: %s", a.index, why)
		}
		if info.failures > 0 {
			// hash_indexing_failures counts attempts: a HASH written while
			// the index scans the existing keys can fail twice.
			return errorf(adbc.StatusInvalidData, "the index had %s (the last: %s: %s): fix those values and run adopt again",
				plural(info.failures, "indexing failure"), info.lastErrorKey, info.lastError)
		}
		if !info.indexing && info.percent >= 1 {
			if info.numDocs < a.stats.rows {
				a.progress(fmt.Sprintf("the index has %d of the %d HASHes (the application may have deleted some meanwhile)", info.numDocs, a.stats.rows))
			}
			return nil
		}
		if time.Since(last) > 5*time.Second {
			a.progress(fmt.Sprintf("indexing: %.0f%%", 100*info.percent))
			last = time.Now()
		}
		select {
		case <-ctx.Done():
			return wrapRedis(ctx.Err(), "adopt stopped")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
