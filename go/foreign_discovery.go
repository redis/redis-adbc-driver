// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

// OptionStringForeignIndexesDiscovery says when a connection with
// adbc.redis.foreign_indexes=true registers (unmanaged mode) or imports
// (managed mode) an application HASH index that has no redis_foreign
// registration yet (#811).
const OptionStringForeignIndexesDiscovery = "adbc.redis.foreign_indexes_discovery"

const (
	// foreignDiscoveryOpen (the default) handles every new application
	// index when a connection opens or enables foreign_indexes.
	foreignDiscoveryOpen = "open"
	// foreignDiscoveryReference handles only the redis_foreign tables that a
	// statement, GetTableSchema or an ingestion names, before it runs.
	foreignDiscoveryReference = "reference"
	// foreignDiscoveryExisting never registers or imports: the connection
	// reads existing registrations only and writes no foreign metadata.
	foreignDiscoveryExisting = "existing"
)

func parseForeignDiscovery(value string) (string, error) {
	switch value {
	case "", foreignDiscoveryOpen:
		return foreignDiscoveryOpen, nil
	case foreignDiscoveryReference, foreignDiscoveryExisting:
		return value, nil
	}
	return "", errorf(adbc.StatusInvalidArgument, "%s must be open, reference or existing", OptionStringForeignIndexesDiscovery)
}

// discoversAtOpen reports whether opening a connection, or enabling
// foreign_indexes on one, registers every new application index.
func (s *store) discoversAtOpen() bool {
	return s.foreignDiscovery == "" || s.foreignDiscovery == foreignDiscoveryOpen
}

// foreignSource reads application indexes and HASHes outside the managed
// snapshot contract.
func (s *store) foreignSource() *store {
	return &store{client: s.client, foreignIndexes: true, flex: s.flex}
}

// foreignModeError fails a statement that names a redis_foreign table whose
// registration is in the other ownership mode. Discovery leaves such a
// registration alone instead of failing the connection (#811).
func (s *store) foreignModeError(meta *tableMeta) error {
	if meta == nil || meta.Schema != foreignSchema || !s.foreignIndexes {
		return nil
	}
	mode, registered := "managed", "managed"
	if s.foreignIndexesMode == "unmanaged" {
		mode = "unmanaged"
	}
	if meta.Unmanaged {
		registered = "unmanaged"
	}
	if mode == registered {
		return nil
	}
	return errorf(adbc.StatusInvalidState, "foreign table %q ownership mode differs: it is registered in %s mode, not this connection's %s mode; explicitly DROP its registration before changing modes", meta.Name, registered, mode)
}

// registerForeign registers (unmanaged mode) or imports (managed mode) one
// application index into redis_foreign. sctx pins the catalog the caller
// listed or looked the index up under. It reports false, with no error,
// when there is no such application index, including one dropped since it
// was listed (#812).
func (s *store) registerForeign(ctx, sctx context.Context, source *store, name string) (bool, error) {
	meta, info, err := source.inspectForeign(sctx, name)
	if errors.Is(err, errNoForeignIndex) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, prefix := range info.prefixes {
		if prefixesOverlap(prefix, metaPrefix) {
			return false, errorf(adbc.StatusInvalidArgument, "source index overlaps driver control storage")
		}
	}
	if s.foreignIndexesMode == "unmanaged" {
		meta.Unmanaged, meta.UnmanagedForeign = true, true
		meta.UnmanagedPrefixes, meta.UnmanagedFilter = info.prefixes, info.filter
		return true, s.registerUnmanaged(ctx, meta)
	}
	reader, err := s.snapshotForeignImportReader(sctx, source, meta)
	if err != nil {
		return false, err
	}
	return true, s.importSnapshotTable(ctx, meta, foreignSchema, name, true, nil, reader)
}

// ensureForeign registers one application index unless sctx's catalog pin
// already has a registration for it, in either ownership mode. When the
// attempt fails, a fresh pin that shows a registration (another connection
// registered the index meanwhile), or a direct native reply that the index
// does not exist (the application dropped it), leaves nothing for this
// connection to do. Neither case resends the attempt.
func (s *store) ensureForeign(ctx, sctx context.Context, source *store, name string) error {
	exists, err := s.tableExists(sctx, foreignSchema, name)
	if err != nil || exists {
		return err
	}
	_, failure := s.registerForeign(ctx, sctx, source, name)
	if failure == nil {
		return nil
	}
	cctx, pin, err := s.acquireSnapshot(ctx)
	if err != nil {
		return failure
	}
	defer pin.release()
	if exists, err := s.tableExists(cctx, foreignSchema, name); err == nil && exists {
		return nil
	}
	if err := source.searchDo(cctx, name, "FT.INFO", name).Err(); indexMissing(err) {
		return nil
	}
	return failure
}

// registerReferencedForeign registers, with foreign_indexes_discovery=
// reference, each named redis_foreign table that has no registration yet.
// Callers run it before taking the catalog pin they execute under, so that
// pin sees the registrations. A name that is not an application index
// registers nothing; execution then reports the missing table.
func (s *store) registerReferencedForeign(ctx context.Context, names []string) error {
	if len(names) == 0 || s == nil || !s.snapshots || !s.foreignIndexes || s.foreignDiscovery != foreignDiscoveryReference || s.restrictedReader || s.hasSharedReadView() {
		return nil
	}
	if s.flexEnabled() && s.foreignIndexesMode != "unmanaged" {
		return flexUnsupported("managed foreign indexes")
	}
	source := s.foreignSource()
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	sctx, pin, err := s.acquireSnapshot(ctx)
	if err != nil {
		return err
	}
	defer pin.release()
	for _, name := range names {
		if err := s.ensureForeign(ctx, sctx, source, name); err != nil {
			return err
		}
	}
	return nil
}

// resolver resolves table names as the connection's statements do, without
// starting an execution: it has no metrics, worker budget or plan cache.
func (c *connectionImpl) resolver() *executor {
	return &executor{store: c.store, sess: c.sess, schema: catalogSchema(c.sess.currentCatalog(), c.sess.currentSchema())}
}

// registerForeignReferences applies foreign_indexes_discovery=reference to a
// parsed script before execution takes its catalog pin. A script that does
// not parse registers nothing; execution reports the syntax error.
func (s *statementImpl) registerForeignReferences(ctx context.Context) error {
	st := s.conn.store
	if st == nil || st.foreignDiscovery != foreignDiscoveryReference || !st.foreignIndexes || s.substrait != nil || s.ingest.TableName != "" || s.conn.sess.adbcTransactionActive() || s.conn.sess.hasManagedTransactionModes() {
		return nil
	}
	parsed, err := s.parse()
	if err != nil {
		return nil
	}
	for _, ps := range parsed {
		if tx, ok := ps.Stmt.(*TransactionStmt); ok && tx.Modes.requiresManagedSources() {
			return nil
		}
	}
	return st.registerReferencedForeign(ctx, s.conn.resolver().foreignReferences(parsed))
}

// registerIngestForeign applies foreign_indexes_discovery=reference to an
// Arrow append target. Other ingestion modes cannot write a foreign table.
func (s *statementImpl) registerIngestForeign(ctx context.Context) error {
	st, opts := s.conn.store, s.ingest
	if st == nil || st.foreignDiscovery != foreignDiscoveryReference || !st.foreignIndexes || opts.Temporary ||
		opts.Mode != adbc.OptionValueIngestModeAppend && opts.Mode != adbc.OptionValueIngestModeCreateAppend {
		return nil
	}
	t := TableName{Catalog: opts.CatalogName, Schema: opts.SchemaName, Name: opts.TableName}
	return st.registerReferencedForeign(ctx, s.conn.resolver().foreignReference(t))
}

var (
	tableNameType = reflect.TypeFor[TableName]()
	cteType       = reflect.TypeFor[CTE]()
)

// foreignReferences returns the redis_foreign tables that parsed statements
// name, resolved as execution resolves them, sorted and without duplicates.
// DROP targets are left out: dropping a table that has no registration
// registers nothing. An unqualified name that matches a WITH query of the
// script is that query, not a table.
func (e *executor) foreignReferences(parsed []ParsedStmt) []string {
	if e.store == nil || !e.store.foreignIndexes {
		return nil
	}
	var refs []TableName
	ctes := map[string]bool{}
	seen := map[uintptr]bool{}
	for _, ps := range parsed {
		switch ps.Stmt.(type) {
		case *DropTableStmt, *DropViewStmt, *DropMatViewStmt:
			continue
		}
		collectTableNames(reflect.ValueOf(ps.Stmt), seen, &refs, ctes)
	}
	var names []string
	for _, t := range refs {
		if t.Schema == "" && ctes[t.Name] {
			continue
		}
		if schema, name, err := e.resolveTable(t); err == nil && schema == foreignSchema {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// foreignReference returns name's table when it resolves to redis_foreign.
func (e *executor) foreignReference(t TableName) []string {
	if e.store == nil || !e.store.foreignIndexes {
		return nil
	}
	if schema, name, err := e.resolveTable(t); err == nil && schema == foreignSchema {
		return []string{name}
	}
	return nil
}

// collectTableNames appends every TableName in an AST. It follows exported
// fields only: unexported ones hold execution caches, such as a planned
// subquery, which are not part of the statement's text.
func collectTableNames(v reflect.Value, seen map[uintptr]bool, out *[]TableName, ctes map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || seen[v.Pointer()] {
			return
		}
		seen[v.Pointer()] = true
		collectTableNames(v.Elem(), seen, out, ctes)
	case reflect.Interface:
		if !v.IsNil() {
			collectTableNames(v.Elem(), seen, out, ctes)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			collectTableNames(v.Index(i), seen, out, ctes)
		}
	case reflect.Struct:
		t := v.Type()
		if t == tableNameType {
			*out = append(*out, v.Interface().(TableName))
			return
		}
		if t == cteType {
			ctes[v.FieldByName("Name").String()] = true
		}
		for i := range v.NumField() {
			if t.Field(i).IsExported() {
				collectTableNames(v.Field(i), seen, out, ctes)
			}
		}
	}
}
