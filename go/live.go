// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const (
	// OptionStringLiveTables enables SQL access to registered, application-owned
	// HASHes. Managed tables keep their mandatory statement snapshots.
	OptionStringLiveTables = "adbc.redis.live_tables"
	liveSchema             = "redis_live"
	livePrefix             = metaPrefix + "live:1:"
	liveRegistry           = livePrefix + "tables"
	liveIndexPrefix        = "adbc_live1_{meta}_"
	liveMaxTables          = 1024
)

type liveRecord struct {
	State string     `json:"state"`
	Meta  *tableMeta `json:"meta"`
	// Pending owns the shadow (evolving/aborting) or retired (retiring) index.
	Pending       *tableMeta `json:"pending,omitempty"`
	CreateRefused bool       `json:"create_refused,omitempty"`
}

// LiveHashRegistration describes a live table. Index is driver-owned; Prefix
// still belongs to the application. Applied is true only after publication.
type LiveHashRegistration struct {
	Table   string       `json:"table"`
	Prefix  string       `json:"prefix"`
	Index   string       `json:"index"`
	Columns []HashColumn `json:"columns"`
	Applied bool         `json:"applied"`
}

func validLivePrefix(prefix string) error {
	if prefix == "" || !utf8.ValidString(prefix) || strings.Contains(prefix, "{meta}") || strings.HasPrefix(prefix, "adbc:") || strings.HasPrefix("adbc:", prefix) {
		return errorf(adbc.StatusInvalidArgument, "live HASH prefix must be nonempty and outside driver control/storage namespaces")
	}
	return nil
}

func (s *store) checkLiveNamespace(ctx context.Context) error {
	if !s.snapshots {
		return errorf(adbc.StatusInvalidState, "live tables require a normal SQL connection, not a retained-result-only connection")
	}
	sctx, pin, err := s.acquireSnapshot(ctx)
	if err != nil {
		return err
	}
	defer pin.release()
	used, err := s.redis(sctx).SIsMember(sctx, schemasKey, liveSchema).Result()
	if err != nil {
		return err
	}
	if used {
		return errorf(adbc.StatusAlreadyExists, "redis_live already exists as a managed schema")
	}
	return nil
}

// RegisterLiveHashes registers application HASHes without copying or modifying
// them. The shaping options match AdoptHashes, but Schema must be redis_live
// (or empty) or an existing live schema, and source indexes/TrustStrings are
// not accepted. Without Apply,
// only schema inference is performed. A failed registration retains its private
// index identity; ResumeLiveHashes observes it without replaying FT.CREATE.
func RegisterLiveHashes(ctx context.Context, options map[string]string, o HashAdoptOptions) (_ *LiveHashRegistration, err error) {
	defer func() { err = callerStopped(err, "live registration stopped") }()
	if err := validLivePrefix(o.Prefix); err != nil {
		return nil, err
	}
	if o.Index != "" || o.TrustStrings || o.operation != nil {
		return nil, errorf(adbc.StatusInvalidArgument, "live registration uses a live schema and a driver-owned index; source indexes, trusted strings and retained operations are unsupported")
	}
	c, err := dialHashes(ctx, options)
	if err != nil {
		return nil, err
	}
	defer c.close(ctx)
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	ref, err := c.st.liveAPIRef(ctx, o.Schema)
	if err != nil {
		return nil, err
	}
	name := o.Table
	if name == "" {
		name = TableNameForPrefix(o.Prefix)
	}
	if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return nil, errorf(adbc.StatusInvalidArgument, "a live table name is required")
	}
	progress := o.Progress
	if progress == nil {
		progress = func(string) {}
	}
	a := &adopter{c: c, o: o, schema: ref.schema, table: name, index: liveIndexPrefix + snapshotID(), progress: progress, res: &HashAdoption{Report: &HashReport{Prefix: o.Prefix}}}
	if err := a.read(ctx); err != nil {
		return nil, err
	}
	meta, err := a.plan()
	if err != nil {
		return nil, err
	}
	meta.Live, meta.Schema, meta.LiveSchemaID = true, ref.schema, ref.id
	c.st.setLiveIndexMode(meta)
	if len(meta.Columns) > 1024 {
		return nil, errorf(adbc.StatusInvalidArgument, "live tables support at most 1024 columns")
	}
	for i := range meta.Columns {
		col := &meta.Columns[i]
		if !utf8.ValidString(col.Name) || !utf8.ValidString(col.field()) || strings.HasPrefix(col.Name, "__") || strings.HasPrefix(col.field(), "__") {
			return nil, errorf(adbc.StatusInvalidArgument, "live column/field %q is reserved", col.Name)
		}
		// Application writes can introduce either fact at any time. Never learn
		// an optimistic index encoding from one initial source scan.
		col.NaNs = col.Type.Kind.isFloat()
		if col.Type.Kind == KindString {
			col.TagsChecked, col.TagValues = true, tagsTruncated
		}
	}
	res := &LiveHashRegistration{Table: ref.schema + "." + name, Prefix: o.Prefix, Index: a.index, Columns: a.res.Report.Columns}
	if !o.Apply {
		res.Index = ""
		return res, nil
	}
	if err := c.st.initializeSnapshotImport(ctx); err != nil {
		return res, err
	}
	// Do not hide a managed schema which an older driver allowed to use this
	// name. Catalog access remains under a real metadata pin.
	sctx, pin, err := c.st.acquireSnapshot(ctx)
	if err != nil {
		return res, err
	}
	used, err := c.st.redis(sctx).SIsMember(sctx, schemasKey, liveSchema).Result()
	pin.release()
	if err != nil {
		return res, err
	}
	if used {
		return res, errorf(adbc.StatusAlreadyExists, "redis_live already exists as a managed schema")
	}
	raw, err := c.st.reserveLive(ctx, meta)
	if err != nil {
		return res, err
	}
	res.Table = meta.Schema + "." + name

	if err := c.st.searchDo(ctx, a.index, liveIndexArgs(meta)...).Err(); err != nil {
		return res, wrapRedis(err, "live index creation failed; registration identity retained; do not replay an uncertain create")
	}
	if err := a.waitIndexed(ctx); err != nil {
		return res, err
	}
	if err := c.st.publishLive(ctx, name, raw, meta); err != nil {
		return res, err
	}
	res.Applied = true
	return res, nil
}

// Keep exact document keys out of Search expressions: @__key can evaluate to
// NULL for NUL-containing keys. SQL collection membership is checked against the
// original bytes before INKEYS/fetch. The prefix index may also cover nested
// HASHes, but those can never become SQL rows.
//
// A plain index (setLiveIndexMode) omits PAYLOAD_FIELD, which Search on Flex
// refuses ("Unsupported argument for Flex index"); it has no payloads, so an
// application __payload field is an ordinary unindexed field there.
func liveIndexArgs(m *tableMeta) []any {
	args := []any{"FT.CREATE", m.index(), "ON", "HASH", "PREFIX", 1, m.prefix(),
		"LANGUAGE_FIELD", "__adbc_language", "SCORE_FIELD", "__adbc_score"}
	if !m.PlainIndex {
		args = append(args, "PAYLOAD_FIELD", "__adbc_payload")
	}
	args = append(args, "SCHEMA", rowIDField, "NUMERIC")
	for _, c := range m.Columns {
		if c.Indexed {
			args = append(args, liveIndexAttrArgs(c)...)
		}
	}
	return args
}

// liveIndexAttrArgs is the attribute of an indexed live column: indexAttrArgs
// without a TAG key mirror, which only managed Flex reads use. A default-mode
// column keeps its SORTABLE attribute; a plain one (Flex mode) has neither
// SORTABLE nor INDEXEMPTY.
func liveIndexAttrArgs(c columnMeta) []any { return indexAttrArgsMirror(c, false) }

// setLiveIndexMode gives a new live registration, or the candidate definition
// of an evolution, the index layout of this connection's mode. Flex mode
// builds a plain index, as it does for managed tables (see createTable). The
// flag is part of the registration, so validation, resume and replacement
// rebuild the same definition, and the planner pushes down only what a plain
// index answers (tagLookup, inPipeline, loadsExactly). A default-mode
// connection refuses a plain registration (liveTable).
func (s *store) setLiveIndexMode(meta *tableMeta) {
	plain := s.flexEnabled()
	meta.PlainIndex = plain
	for i := range meta.Columns {
		meta.Columns[i].PlainIndex = plain
	}
}

func (s *store) publishLive(ctx context.Context, name, before string, meta *tableMeta) error {
	if err := s.validateLiveIndex(ctx, meta); err != nil {
		return err
	}
	after, err := marshalLiveRecord(liveRecord{State: "ready", Meta: meta})
	if err != nil {
		return err
	}
	n, err := once(ctx, s.client, "FCALL", redisFunctionName(`
if redis.call('HGET',KEYS[1],ARGV[1]) ~= ARGV[2] then return 0 end
redis.call('HSET',KEYS[1],ARGV[1],ARGV[3]); return 1`), 1, liveRefOf(meta).registry(), name, before, string(after)).Int()
	if err != nil {
		return wrapRedis(err, "live registration publication outcome is uncertain")
	}
	if n != 1 {
		return errorf(adbc.StatusInvalidState, "live registration changed during publication")
	}
	return nil
}

// ResumeLiveHashes completes a registration whose generated index already
// exists. It never recreates a missing index or replays an uncertain mutation.
func ResumeLiveHashes(ctx context.Context, options map[string]string, table string) error {
	return ResumeLiveHashesInSchema(ctx, options, liveSchema, table)
}

// ResumeLiveHashesInSchema is ResumeLiveHashes for a named live schema.
func ResumeLiveHashesInSchema(ctx context.Context, options map[string]string, schema, table string) (err error) {
	defer func() { err = callerStopped(err, "live resume stopped") }()
	c, err := dialHashes(ctx, options)
	if err != nil {
		return err
	}
	defer c.close(ctx)
	ref, err := c.st.liveAPIRef(ctx, schema)
	if err != nil {
		return err
	}
	raw, r, err := c.st.readLiveRecord(ctx, ref, table)
	if err != nil {
		return err
	}
	if r.State == "ready" {
		return c.st.validateLiveIndex(ctx, r.Meta)
	}
	if r.Pending != nil {
		return c.st.resumeLiveEvolution(ctx, raw, r)
	}
	if r.State != "building" {
		return errorf(adbc.StatusInvalidState, "live table is being removed")
	}
	a := &adopter{c: c, index: r.Meta.index(), o: HashAdoptOptions{Prefix: r.Meta.prefix()}, progress: func(string) {}}
	if err := a.waitIndexed(ctx); err != nil {
		return err
	}
	return c.st.publishLive(ctx, table, raw, r.Meta)
}

func (s *store) readLiveRecord(ctx context.Context, ref liveRef, name string) (string, *liveRecord, error) {
	raw, err := s.client.HGet(ctx, ref.registry(), name).Result()
	return decodeLiveRecord(ref, name, raw, err)
}

func decodeLiveRecord(ref liveRef, name, raw string, err error) (string, *liveRecord, error) {
	if errors.Is(err, goredis.Nil) {
		return "", nil, tableNotFound(ref.schema, name)
	}
	if err != nil {
		return "", nil, wrapRedis(err, "failed to read live registration")
	}
	var r liveRecord
	if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Meta == nil {
		return "", nil, errorf(adbc.StatusIO, "invalid live registration")
	}
	if !r.resolveSchema(ref) {
		return "", nil, errorf(adbc.StatusIO, "invalid live ownership descriptor")
	}
	if r.Pending != nil {
		if r.State != "evolving" && r.State != "retiring" && r.State != "aborting" || !validLiveEvolutionPair(r.Meta, r.Pending) {
			return "", nil, errorf(adbc.StatusIO, "invalid live evolution descriptor")
		}
	}
	m := r.Meta
	if !m.Live || !m.Adopted || !m.KeyRows || m.AppIndex || m.Foreign || m.Schema != ref.schema || m.Name != name || !strings.HasPrefix(m.IndexName, liveIndexPrefix) || len(strings.TrimPrefix(m.IndexName, liveIndexPrefix)) != 32 || validLivePrefix(m.KeyPrefix) != nil || m.SnapshotRows != nil || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 {
		return "", nil, errorf(adbc.StatusIO, "invalid live ownership descriptor")
	}
	return raw, &r, nil
}

func (s *store) validateLiveIndex(ctx context.Context, m *tableMeta) error {
	reply, err := s.searchDo(ctx, m.index(), "FT.INFO", m.index()).Result()
	return checkLiveIndexReply(m, reply, err, false)
}

func (s *store) validateLiveSourceIndex(ctx context.Context, m *tableMeta) error {
	reply, err := s.searchDo(ctx, m.index(), "FT.INFO", m.index()).Result()
	return checkLiveIndexReply(m, reply, err, s.flexEnabled())
}

func checkLiveIndexReply(m *tableMeta, reply any, err error, flexSource bool) error {
	if err != nil {
		return wrapRedis(err, "live table index is unavailable")
	}
	i := indexInfoOf(reply)
	if i.keyType != "HASH" || len(i.prefixes) != 1 || i.prefixes[0] != m.prefix() || i.filter != "" {
		return errorf(adbc.StatusInvalidState, "live index definition changed")
	}
	if i.indexing || i.percent < 1 || i.failures != 0 && !(flexSource && liveFlexTagFailures(reply, i)) {
		return errorf(adbc.StatusInvalidData, "live index is not ready or has indexing failures; check source field encodings")
	}
	return validateLiveIndexDefinition(m, i)
}

// Flex live execution scans the source prefix and checks SQL predicates on
// the HASHes. A failed TAG posting can therefore be ignored when the field
// counters account for every failure. Registration and index replacement
// still require a healthy index.
func liveFlexTagFailures(reply any, info indexInfo) bool {
	const tagFailure = "SEARCH_GENERIC Tag indexing failed"
	if info.lastError != tagFailure || info.failures <= 0 {
		return false
	}
	fields, _ := redisReplyFields(reply)
	stats, _ := fields["field statistics"].([]any)
	remaining := info.failures
	seen := make(map[string]bool, len(stats))
	for _, stat := range stats {
		field, _ := redisReplyFields(stat)
		id, _ := field["identifier"].(string)
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
		errs, _ := redisReplyFields(field["Index Errors"])
		count, ok := redisReplyInt64(errs["indexing failures"])
		if !ok || count < 0 || count > remaining {
			return false
		}
		if count == 0 {
			continue
		}
		attributed := slices.ContainsFunc(info.attrs, func(attr indexAttr) bool {
			return attr.identifier == id && attr.name == field["attribute"] && attr.typ == "TAG"
		})
		if !attributed || errs["last indexing error"] != tagFailure {
			return false
		}
		remaining -= count
	}
	return remaining == 0
}

func validateLiveIndexDefinition(m *tableMeta, i indexInfo) error {
	if i.keyType != "HASH" || len(i.prefixes) != 1 || i.prefixes[0] != m.prefix() || i.filter != "" {
		return errorf(adbc.StatusInvalidState, "live index definition changed")
	}
	dummy := false
	for _, a := range i.attrs {
		if a.identifier == rowIDField && a.name == rowIDField && a.typ == "NUMERIC" && len(a.options) == 0 {
			dummy = true
		}
	}
	if !dummy {
		return errorf(adbc.StatusInvalidState, "live index key attribute changed")
	}
	want := 1
	for _, c := range m.Columns {
		if !c.Indexed {
			continue
		}
		want++
		args := liveIndexAttrArgs(c)
		// An attribute's identifier and alias must continue to identify the
		// registered HASH field. Type/options are checked against FT.CREATE.
		found := false
		for _, a := range i.attrs {
			if a.identifier == c.field() && a.name == c.field() && strings.EqualFold(a.typ, fmt.Sprint(args[1])) {
				expected := indexAttrOf(append([]any{"identifier", c.field(), "attribute", c.field(), "type", args[1]}, args[2:]...))
				actual := slices.Clone(a.options)
				// Numeric sortable fields are inherently unnormalized; Search
				// may report UNF even when FT.CREATE omitted that redundant flag.
				if a.typ == "NUMERIC" {
					actual = slices.DeleteFunc(actual, func(v string) bool { return v == "UNF" })
				}
				slices.Sort(expected.options)
				slices.Sort(actual)
				found = slices.Equal(expected.options, actual)
			}
		}
		if !found {
			return errorf(adbc.StatusInvalidState, "live index attribute changed")
		}
	}
	if len(i.attrs) != want {
		return errorf(adbc.StatusInvalidState, "live index schema changed")
	}
	return nil
}

func (s *store) liveTable(ctx context.Context, ref liveRef, name string) (*tableMeta, error) {
	if !s.liveTables {
		return nil, tableNotFound(ref.schema, name)
	}
	if sharedSnapshotScope(ctx) {
		return nil, errorf(adbc.StatusNotImplemented, "live tables do not participate in shared read snapshots")
	}
	if scope := snapshotOf(ctx); scope != nil && scope.write && !isLiveSourceRead(ctx) {
		// A managed write may read a live table only as a FROM item (see
		// liveSourceRead). Live tables are never managed DDL or DML targets.
		return nil, errorf(adbc.StatusNotImplemented, "managed writes cannot access live tables")
	}
	var raw string
	var r *liveRecord
	var info *goredis.Cmd
	var err error
	point, _ := ctx.Value(livePointReadKey{}).(*livePointRead)
	if hint := s.livePointHint.Load(); point != nil && hint != nil && hint.ref == ref && hint.name == name {
		raw, r, info, err = s.readLivePointRegistration(ctx, ref, name, hint)
	} else {
		raw, r, err = s.readLiveRecord(ctx, ref, name)
	}
	if err != nil {
		return nil, err
	}
	if r.State != "ready" {
		return nil, errorf(adbc.StatusInvalidState, "live registration is %s", r.State)
	}
	if r.Meta.PlainIndex && !s.flexEnabled() {
		// A plain index is Flex mode's: default mode lacks its Search on Flex
		// safeguards (liveCandidates, rowCallBytes), as for managed tables.
		return nil, s.flexTableRequired(r.Meta)
	}
	if info != nil {
		reply, indexErr := info.Result()
		err = checkLiveIndexReply(r.Meta, reply, indexErr, s.flexEnabled())
	} else {
		err = s.validateLiveSourceIndex(ctx, r.Meta)
	}
	if err != nil {
		return nil, err
	}
	if point != nil {
		s.livePointHint.Store(&livePointIndexHint{ref, name, r.Meta.index(), r.Meta.prefix(), raw})
	}
	if _, packed := ctx.Value(packedHashWritesKey{}).(*connectionImpl); point != nil || packed {
		r.Meta.liveRegistrationImage = raw
	}
	r.Meta.readAt = time.Now()
	hydrateCatalogOIDs(r.Meta)
	return r.Meta, nil
}

type liveSourceReadKey struct{}

// liveSourceRead marks the lookup of a FROM item (including MERGE USING,
// UPDATE … FROM and view bodies). A managed write may read a live table there
// with the semantics of other application-owned sources: the live rows are
// read as they are, without a point-in-time snapshot, and only the managed
// target is published atomically. The marker is never set for write targets,
// so managed DDL/DML still cannot address a live table.
func liveSourceRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveSourceReadKey{}, true)
}

func isLiveSourceRead(ctx context.Context) bool {
	v, _ := ctx.Value(liveSourceReadKey{}).(bool)
	return v
}

func (s *store) liveNames(ctx context.Context, ref liveRef) ([]string, error) {
	if !s.liveTables {
		return nil, nil
	}
	n, err := s.client.HLen(ctx, ref.registry()).Result()
	if err != nil {
		return nil, err
	}
	if n > liveMaxTables {
		return nil, errorf(adbc.StatusIO, "live table capacity exceeded")
	}
	entries, err := s.client.HGetAll(ctx, ref.registry()).Result()
	if err != nil {
		return nil, err
	}
	var names []string
	for name, raw := range entries {
		var r liveRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, errorf(adbc.StatusIO, "invalid live registration")
		}
		if r.State == "ready" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func (s *store) checkLiveIdentity(ctx context.Context, m *tableMeta) error {
	_, err := s.liveIdentity(ctx, m)
	return err
}

func (s *store) liveIdentity(ctx context.Context, m *tableMeta) (string, error) {
	raw, r, err := s.readLiveRecord(ctx, liveRefOf(m), m.Name)
	if err != nil {
		return "", err
	}
	if r.State != "ready" || r.Meta.prefix() != m.prefix() || r.Meta.index() != m.index() || r.Meta.LiveVersion != m.LiveVersion {
		return "", errorf(adbc.StatusInvalidState, "live registration changed during execution")
	}
	return raw, nil
}

// Search aggregate LOAD @__key can return NULL for binary document keys. Keep
// exact keys from bounded source SCAN pages, ask Search only for membership,
// and fetch authoritative HASH images. INKEYS avoids deep Search OFFSET caps.
//
// Live registrations define membership by their source prefix. On Flex a
// negative INKEYS result is inconclusive at any size (MOD-21916), so evaluate
// the full SQL predicate against the scanned HASHes.
func (s *store) liveCandidates(ctx context.Context, m *tableMeta, query string, keys []string) ([]string, error) {
	if err := s.checkLiveIdentity(ctx, m); err != nil {
		return nil, err
	}
	if query == "" || query == "*" || len(keys) == 0 || s.flexEnabled() {
		return keys, nil
	}
	cap := s.paginationCaps(ctx, m.index())[0]
	if cap < 1 {
		return keys, nil
	} // full SQL residual remains active
	page := int(min(int64(128), cap))
	var out []string
	for start := 0; start < len(keys); start += page {
		batch := keys[start:min(start+page, len(keys))]
		args := []any{"FT.SEARCH", m.index(), query, "NOCONTENT", "INKEYS", len(batch)}
		allowed := make(map[string]bool, len(batch))
		for _, key := range batch {
			args = append(args, key)
			allowed[key] = true
		}
		args = append(args, "LIMIT", 0, len(batch), "TIMEOUT", 0, "DIALECT", 2)
		reply, err := s.searchDo(ctx, m.index(), args...).Result()
		if err != nil {
			return nil, wrapRedis(err, "live candidate lookup failed")
		}
		if snapshotReplyWarning(reply) {
			return nil, errorf(adbc.StatusIO, "live candidate lookup returned a partial-result warning")
		}
		matched, err := parseSearchKeys(reply)
		if err != nil {
			return nil, err
		}
		count, err := parseSearchCount(reply)
		if err != nil {
			return nil, err
		}
		if count != int64(len(matched)) {
			return nil, errorf(adbc.StatusIO, "live candidate lookup was incomplete")
		}
		for _, key := range matched {
			if !allowed[key] {
				return nil, errorf(adbc.StatusIO, "live candidate key is outside its requested batch")
			}
			delete(allowed, key)
		}
		// allowed now holds the excluded keys; keep the SCAN order.
		for _, key := range batch {
			if !allowed[key] {
				out = append(out, key)
			}
		}
	}
	return out, nil
}

// Live mutations check registration identity between rows and never replay an
// uncertain reply. The shared script preserves TTLs/unknown fields and refuses
// to recreate a vanished row or remove its last field.
func (s *store) updateLiveRows(ctx context.Context, m *tableMeta, changes []rowChange) error {
	if err := s.checkKeyRowsKept(ctx, m, changes); err != nil {
		return err
	}
	for _, ch := range changes {
		if err := cancelled(ctx); err != nil {
			return err
		}
		if !isRowKey(m.prefix(), ch.key) {
			return errorf(adbc.StatusIO, "live UPDATE key is outside its registered collection")
		}
		if err := s.checkLiveIdentity(ctx, m); err != nil {
			return err
		}
		args := []any{"FCALL", redisFunctionName(keyRowUpdateLua), 1, ch.key}
		args = append(args, keyRowArgs(ch)...)
		wide := false
		if s.flexEnabled() && len(ch.set) > 0 {
			size := rowCallSize(args)
			wide = size > s.rowCallBytes() && size <= liveNativeWriteMaxBytes
		}
		if wide && len(ch.del) == 0 {
			if err := s.writeLiveWideHash(ctx, m, ch.key, ch.set, false); err != nil {
				return err
			}
			continue
		}
		n, err := once(ctx, s.redis(ctx), args...).Int()
		if wide && liveLuaArgsRefused(err, redisFunctionName(keyRowUpdateLua)) {
			if err := s.updateLiveWideMixedHash(ctx, m, ch); err != nil {
				return err
			}
			continue
		}
		if liveFCALLRefused(err) {
			return liveRefused(err, "live UPDATE refused by Redis ACL before it ran; this row is unchanged; earlier row changes may have applied")
		}
		if err != nil {
			return wrapRedis(err, "live UPDATE outcome is uncertain; earlier row changes may have applied")
		}
		if n == 0 {
			return stateErrorf("40001", "live row disappeared during UPDATE; earlier row changes may have applied")
		}
		if n == -1 {
			return errEmptiesRow(m, ch.key)
		}
	}
	return nil
}

func (s *store) deleteLiveKeys(ctx context.Context, m *tableMeta, keys []string) error {
	for _, key := range keys {
		if err := cancelled(ctx); err != nil {
			return err
		}
		if !isRowKey(m.prefix(), key) {
			return errorf(adbc.StatusIO, "live DELETE key is outside its registered collection")
		}
		if err := s.checkLiveIdentity(ctx, m); err != nil {
			return err
		}
		n, err := once(ctx, s.redis(ctx), "FCALL", redisFunctionName(`if redis.call('TYPE',KEYS[1]).ok ~= 'hash' then return 0 end; return redis.call('DEL',KEYS[1])`), 1, key).Int()
		if liveFCALLRefused(err) {
			return liveRefused(err, "live DELETE refused by Redis ACL before it ran; this row is unchanged; earlier row changes may have applied")
		}
		if err != nil {
			return wrapRedis(err, "live DELETE outcome is uncertain; earlier row changes may have applied")
		}
		if n != 1 {
			return stateErrorf("40001", "live row disappeared or changed type during DELETE; earlier row changes may have applied")
		}
	}
	return nil
}

// Live writes deliberately run outside managed publication. The isolated store
// can resolve only live tables, so even nested SQL cannot mutate managed rows;
// managed and temporary FROM items are read into memory under a separate read
// snapshot (see liveManagedSources).
// The execution's original transport still owns cancellation and connection Close.
// redis_live targets are recognized here without a catalog read; named live
// schemas are recognized under the managed write pin (see liveWriteRoute).
func (e *executor) tryLiveWrite(ctx context.Context, ps ParsedStmt, params []Value, types []ColType) (bool, execResult, error) {
	if !e.store.liveTables {
		return false, execResult{}, nil
	}
	target := dmlTarget(ps.Stmt)
	if target == nil {
		return false, execResult{}, nil
	}
	schema, _, err := e.resolveTable(*target)
	if err != nil || schema != liveSchema {
		return false, execResult{}, nil
	}
	res, err := e.runLiveWrite(ctx, ps, params, types)
	return true, res, err
}

func dmlTarget(stmt Stmt) *TableName {
	switch st := stmt.(type) {
	case *InsertStmt:
		return &st.Table
	case *UpdateStmt:
		return &st.Table
	case *DeleteStmt:
		return &st.Table
	case *MergeStmt:
		return &st.Table
	}
	return nil
}

// liveWriteRoute reports that a managed write target resolved to a live table.
// The managed statement releases its pin and reruns as an isolated live write;
// no SQL has been planned or executed yet.
type liveWriteRoute struct{}

func (liveWriteRoute) Error() string { return "live write target" }

func (e *executor) runLiveWrite(ctx context.Context, ps ParsedStmt, params []Value, types []ColType) (execResult, error) {
	if snapshotOperationRequestOf(ctx) != nil || e.retained != nil {
		return execResult{}, errorf(adbc.StatusNotImplemented, "live writes cannot prepare retained operations")
	}
	for _, cte := range statementWith(ps.Stmt) {
		if cte.Statement != nil {
			return execResult{}, errorf(adbc.StatusNotImplemented, "live writes do not support modifying CTEs")
		}
	}
	ctx, cancel := statementOperationContext(ctx, e.sess)
	defer cancel()
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	local := *e
	local.store = e.store.liveExecutionStore(ctx)
	local.liveSources = newLiveManagedSources(e)
	defer local.liveSources.release()
	return local.execute(ctx, ps, params, types, nil)
}

// liveExecutionStore is the isolated store for live writes and Arrow appends.
// It reads only live registries; named schemas resolve through the parent
// store under a short metadata pin.
func (s *store) liveExecutionStore(ctx context.Context) *store {
	parent := s
	// The connection's mode carries over: live statements in Flex mode keep its
	// plain-index planning (no TAG prefix queries), INKEYS size checks and
	// Redis Function size ceiling.
	return &store{client: s.redis(ctx), flex: s.flex, flexUndecided: s.flexUndecided, liveTables: true, liveExecution: true, standardArrowProfile: s.standardArrowProfile, arrowInsertBatchRows: s.arrowInsertBatchRows, liveResolve: func(c context.Context, schema string) (liveRef, bool, error) {
		return parent.liveSchemaRef(context.WithValue(c, snapshotContextKey{}, (*snapshotScope)(nil)), schema)
	}}
}

// UnregisterLiveHashes drops only the driver's index and registration. It
// never uses DD and never deletes, expires, rewrites or scans source HASHes.
// A building registration can be removed only after its matching index exists;
// an unknown create with no observable index retains its recovery identity.
func UnregisterLiveHashes(ctx context.Context, options map[string]string, table string) error {
	return UnregisterLiveHashesInSchema(ctx, options, liveSchema, table)
}

// UnregisterLiveHashesInSchema is UnregisterLiveHashes for a named live schema.
// SQL DROP TABLE on a live table runs the same lifecycle.
func UnregisterLiveHashesInSchema(ctx context.Context, options map[string]string, schema, table string) (err error) {
	defer func() { err = callerStopped(err, "live unregistration stopped") }()
	c, err := dialHashes(ctx, options)
	if err != nil {
		return err
	}
	defer c.close(ctx)
	ref, err := c.st.liveAPIRef(ctx, schema)
	if err != nil {
		return err
	}
	return c.st.unregisterLive(ctx, ref, table)
}

func (s *store) unregisterLive(ctx context.Context, ref liveRef, table string) error {
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	raw, r, err := s.readLiveRecord(ctx, ref, table)
	if err != nil {
		return err
	}
	if r.State != "building" && r.State != "ready" && r.State != "deleting" {
		return errorf(adbc.StatusInvalidState, "invalid live lifecycle state")
	}
	{
		// An existing, matching index proves that the only FT.CREATE has
		// executed. The creator can still publish only by CAS of this record.
		// Absence cannot prove a lost/delayed create never ran, so retain it.
		reply, err := s.searchDo(ctx, r.Meta.index(), "FT.INFO", r.Meta.index()).Result()
		if err != nil && !(r.State != "building" && isUnknownIndex(err)) {
			return wrapRedis(err, "unfinished live index creation is unresolved; registration retained")
		}
		if err == nil {
			if err := validateLiveIndexDefinition(r.Meta, indexInfoOf(reply)); err != nil {
				return err
			}
		}
	}
	if r.State != "deleting" {
		r.State = "deleting"
		next, err := marshalLiveRecord(*r)
		if err != nil {
			return err
		}
		n, err := once(ctx, s.client, "FCALL", redisFunctionName(`if redis.call('HGET',KEYS[1],ARGV[1]) ~= ARGV[2] then return 0 end; redis.call('HSET',KEYS[1],ARGV[1],ARGV[3]); return 1`), 1, ref.registry(), table, raw, string(next)).Int()
		if err != nil {
			return wrapRedis(err, "live removal admission outcome is uncertain")
		}
		if n != 1 {
			return errorf(adbc.StatusInvalidState, "live registration changed")
		}
		raw = string(next)
	}
	if err := s.searchDo(ctx, r.Meta.index(), "FT.DROPINDEX", r.Meta.index()).Err(); err != nil && !isUnknownIndex(err) {
		return wrapRedis(err, "live index removal outcome is uncertain; registration retained")
	}
	n, err := once(ctx, s.client, "FCALL", redisFunctionName(liveWithdrawLua), 1, ref.registry(), table, raw).Int()
	if err != nil {
		return wrapRedis(err, "live removal publication outcome is uncertain")
	}
	if n != 1 {
		return errorf(adbc.StatusInvalidState, "live registration changed")
	}
	return nil
}
