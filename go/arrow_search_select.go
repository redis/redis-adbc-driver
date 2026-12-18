// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License").
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// OptionStringArrowSearchTable binds an application-owned search index to a
// statement-local SQL table. An empty value clears the binding.
const OptionStringArrowSearchTable = "adbc.redis.arrow_search_table"

const (
	arrowSearchPageRows       = 1024
	arrowSearchMaxPageBytes   = 8 << 20
	arrowSearchMaxResultBytes = 64 << 20
	arrowSearchMaxLocalCells  = 1 << 20
)

type arrowSearchColumn struct {
	Name             string `json:"name"`
	Field            string `json:"field"`
	Type             string `json:"type"`
	NumericAttribute string `json:"numeric_attribute,omitempty"`
}

type arrowSearchTable struct {
	Name       string              `json:"table"`
	Schema     string              `json:"schema,omitempty"`
	Index      string              `json:"index"`
	Storage    string              `json:"storage"`
	UniqueSort string              `json:"unique_sort,omitempty"`
	Columns    []arrowSearchColumn `json:"columns"`
	meta       tableMeta
}

type arrowSearchPlan struct {
	schema        *arrow.Schema
	terms         []string
	args          []string
	limit         int64
	offset        int64
	pageColumn    int
	pageAttribute string
	desc          bool
	empty         bool
	local         *selectPlan
}

func parseArrowSearchTable(value string) (*arrowSearchTable, error) {
	if value == "" {
		return nil, nil
	}
	table := &arrowSearchTable{}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.DisallowUnknownFields()
	if len(value) > 128<<10 || decoder.Decode(table) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errorf(adbc.StatusInvalidArgument, "invalid ARROW.SEARCH table binding")
	}
	table.Storage = strings.ToUpper(table.Storage)
	if table.Name == "" || table.Index == "" || len(table.Index) > 1024 ||
		(table.Storage != "HASH" && table.Storage != "JSON") ||
		len(table.Columns) < 1 || len(table.Columns) > 64 {
		return nil, errorf(adbc.StatusInvalidArgument, "expected a table, index, HASH or JSON storage, and 1 to 64 columns")
	}
	if table.Schema == "" {
		table.Schema = defaultSchema
	}
	table.meta = tableMeta{Foreign: true, Name: table.Name, Schema: table.Schema}
	seen := make(map[string]bool, len(table.Columns))
	for _, col := range table.Columns {
		typ, err := parseTypeText(col.Type)
		if err != nil || arrowSearchType(typ) == "" {
			return nil, errorf(adbc.StatusInvalidArgument, "unsupported ARROW.SEARCH type for column %q", col.Name)
		}
		if col.Name == "" || isSystemColumn(col.Name) || seen[col.Name] || col.Field == "" ||
			len(col.Field) > 1024 || (table.Storage == "JSON" && !strings.HasPrefix(col.Field, "$")) ||
			(col.NumericAttribute != "" && (typ.Kind != KindInt64 || len(col.NumericAttribute) > 1024 || !simpleName(col.NumericAttribute))) {
			return nil, errorf(adbc.StatusInvalidArgument, "invalid ARROW.SEARCH column %q", col.Name)
		}
		seen[col.Name] = true
		table.meta.Columns = append(table.meta.Columns, columnMeta{
			Name: col.Name, Type: typ, Nullable: true,
			Indexed: col.NumericAttribute != "", Field: col.NumericAttribute,
		})
	}
	if table.UniqueSort != "" {
		i := slices.IndexFunc(table.Columns, func(c arrowSearchColumn) bool { return c.Name == table.UniqueSort })
		if i < 0 || table.Columns[i].NumericAttribute == "" {
			return nil, errorf(adbc.StatusInvalidArgument, "unique_sort must identify a BIGINT column with a numeric_attribute")
		}
	}
	return table, nil
}

func arrowSearchType(t ColType) string {
	switch t.Kind {
	case KindString:
		// Length-constrained strings require SQL conversion/validation.
		if t.Length == 0 && !t.Fixed {
			return "UTF8"
		}
	case KindInt64:
		return "INT64"
	case KindFloat64:
		return "FLOAT64"
	case KindBool:
		return "BOOL"
	}
	if arrow.TypeEqual(t.ArrowType(), arrow.BinaryTypes.Binary) {
		return "BINARY"
	}
	return ""
}

func arrowSearchConstant(expr Expr) bool {
	switch x := expr.(type) {
	case nil, *Literal, *Param:
		return true
	case *Unary:
		if x.Op == "+" || x.Op == "-" {
			_, literal := x.X.(*Literal)
			_, param := x.X.(*Param)
			return literal || param
		}
	}
	return false
}

// The supported predicate tree contains only scalar columns and constants.
func arrowSearchPredicate(expr Expr) bool {
	switch x := expr.(type) {
	case nil, *ColumnRef, *Literal, *Param:
		return true
	case *Binary:
		if x.Op == "AND" || x.Op == "OR" {
			return arrowSearchPredicate(x.L) && arrowSearchPredicate(x.R)
		}
		if flipOp[x.Op] == "" {
			return false
		}
		_, left := x.L.(*ColumnRef)
		_, right := x.R.(*ColumnRef)
		return (left || arrowSearchConstant(x.L)) && (right || arrowSearchConstant(x.R))
	case *IsNull:
		_, column := x.X.(*ColumnRef)
		return column || arrowSearchConstant(x.X)
	case *Unary:
		return x.Op == "NOT" && arrowSearchPredicate(x.X)
	default:
		return false
	}
}

// Validate before binding. This path never opens a managed relation or
// executes a subquery as part of type inference.
func (s *statementImpl) arrowSearchSelect() (*executor, ParsedStmt, error) {
	if s.ingest.TableName != "" || s.ipc.active() || s.substrait != nil || s.operationAction != "" {
		return nil, ParsedStmt{}, errorf(adbc.StatusInvalidState, "ARROW.SEARCH requires a SQL SELECT without ingest, IPC file, Substrait, or operation options")
	}
	if s.conn.store.hasSharedReadView() || s.conn.rbac != nil || s.conn.store != nil && s.conn.store.restrictedReader {
		return nil, ParsedStmt{}, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH is unavailable for shared snapshot or SQL RBAC reads")
	}
	if s.executionBackend == "cuda" || s.streamRequired {
		return nil, ParsedStmt{}, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires buffered CPU execution")
	}
	if s.conn.flex {
		direct, ok := s.conn.store.client.(*directRedisClient)
		if !ok || !direct.arrowSearchBridge || !direct.moduleInfo.supports(arrowFeatureSearchBridge) {
			return nil, ParsedStmt{}, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires a Flex module with Search bridge support")
		}
	}
	parsed, err := s.parse()
	if err != nil {
		return nil, ParsedStmt{}, err
	}
	unsupported := func() (*executor, ParsedStmt, error) {
		return nil, ParsedStmt{}, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH supports one SELECT with column projections, scalar predicates, and column ordering")
	}
	if len(parsed) != 1 {
		return unsupported()
	}
	sel, ok := parsed[0].Stmt.(*SelectStmt)
	if !ok || sel.From == nil || sel.FromSelect != nil || sel.FromFunc != nil || sel.FromLateral ||
		len(sel.FromColumns) > 0 || len(sel.Joins) > 0 || len(sel.With) > 0 || sel.SetOp != nil ||
		sel.Distinct || len(sel.GroupBy) > 0 || sel.GroupingSets != nil || sel.Having != nil ||
		len(sel.Windows) > 0 || sel.Qualify != nil || !arrowSearchPredicate(sel.Where) {
		return unsupported()
	}
	for _, item := range sel.Items {
		if _, ok := item.Expr.(*ColumnRef); !ok && !item.Star {
			return unsupported()
		}
	}
	if !arrowSearchConstant(sel.LimitExpr) || !arrowSearchConstant(sel.OffsetExpr) {
		return unsupported()
	}
	for _, order := range sel.OrderBy {
		switch order.Expr.(type) {
		case *ColumnRef, *Literal:
		default:
			return unsupported()
		}
	}
	e := &executor{sess: s.conn.sess, schema: catalogSchema(s.conn.sess.currentCatalog(), s.conn.sess.currentSchema()), arrowSearchTable: &s.arrowSearch.meta}
	return e, parsed[0], nil
}

func (s *statementImpl) makeArrowSearchPlan(ctx context.Context, e *executor, statement *SelectStmt, params []Value, types []ColType) (arrowSearchPlan, error) {
	e.params = params
	plan, err := e.planSelect(ctx, statement, types)
	if err != nil {
		return arrowSearchPlan{}, err
	}
	table := s.arrowSearch
	out := arrowSearchPlan{schema: resultSchema(plan.columns()), pageColumn: -1, limit: -1, empty: plan.noRows || e.neverTrue(ctx, plan.sel.Where)}
	if plan.sel.Limit != nil {
		out.limit = *plan.sel.Limit
	}
	if plan.sel.Offset != nil {
		out.offset = *plan.sel.Offset
	}
	if out.offset > 1_000_000 {
		return out, errorf(adbc.StatusInvalidArgument, "ARROW.SEARCH supports OFFSET up to 1000000")
	}
	local := false
	if len(plan.order) != 0 {
		col, ok := plan.order[0].expr.(*ColumnRef)
		if len(plan.order) == 1 && ok && table.UniqueSort != "" && col.Name == table.UniqueSort {
			out.desc = plan.order[0].desc
		} else {
			local = true
		}
	}
	if plan.sel.Where != nil && !out.empty {
		env := e.newEnv(ctx, plan.meta.types(), params)
		for _, expr := range conjuncts(plan.sel.Where, nil) {
			ref, _, _, comparison := comparison(expr)
			if !comparison {
				local = true
				continue
			}
			column, _ := plan.meta.column(ref.Name)
			if !column.Indexed {
				local = true
				continue
			}
			term, recheck, ok, err := e.comparisonTerm(expr, plan.meta, env)
			if err != nil {
				return out, err
			}
			if ok && !recheck {
				out.terms = append(out.terms, term)
			}
			local = local || !ok || recheck
		}
	}

	items := plan.items
	if local && !out.empty {
		out.local = plan
		// Apply OFFSET, LIMIT and the exact residual after fetching candidates.
		out.offset, out.limit = 0, -1
		needed := map[string]bool{}
		columnRefs(plan.sel.Where, needed)
		for _, order := range plan.order {
			columnRefs(order.expr, needed)
		}
		for _, item := range plan.items {
			columnRefs(item.expr, needed)
		}
		var columns []resultColumn
		items = nil
		for _, col := range plan.meta.Columns {
			if needed[col.Name] {
				columns = append(columns, resultColumn{Name: col.Name, Type: col.Type})
				items = append(items, planItem{expr: &ColumnRef{Name: col.Name}, typ: col.Type})
			}
		}
		out.schema = resultSchema(columns)
	}
	for _, item := range items {
		col := item.expr.(*ColumnRef)
		i := slices.IndexFunc(table.Columns, func(c arrowSearchColumn) bool { return c.Name == col.Name })
		if i < 0 || len(out.args) == 64*3 {
			return out, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires 1 to 64 bound projected columns")
		}
		if col.Name == table.UniqueSort {
			out.pageColumn = len(out.args) / 3
		}
		out.args = append(out.args, table.Columns[i].Field, "c"+strconv.Itoa(len(out.args)/3), arrowSearchType(item.typ))
	}
	if table.UniqueSort != "" {
		i := slices.IndexFunc(table.Columns, func(c arrowSearchColumn) bool { return c.Name == table.UniqueSort })
		out.pageAttribute = table.Columns[i].NumericAttribute
		if out.pageColumn < 0 {
			out.pageColumn = len(out.args) / 3
			if out.pageColumn == 64 {
				return out, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH has no room for the paging column")
			}
			out.args = append(out.args, table.Columns[i].Field, "page_key", "INT64")
		}
	} else if out.limit > arrowSearchPageRows {
		return out, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires unique_sort to read more than 1024 rows")
	}

	return out, nil
}

type arrowSearchExecution struct{ cancel context.CancelCauseFunc }

func (x *arrowSearchExecution) closeWith(err error) { x.cancel(err) }

func (s *statementImpl) executeArrowSearch(ctx context.Context) (array.RecordReader, int64, error) {
	if s.conn.store == nil || s.conn.store.isClosed() {
		return nil, -1, errConnClosed
	}
	if !s.conn.arrowSearchSingleEndpoint() {
		return nil, -1, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires a single Redis database endpoint")
	}
	ctx, cancelTimeout := statementOperationContext(s.statementTimeoutContext(ctx), s.conn.sess)
	defer cancelTimeout()
	ctx, cancel := context.WithCancelCause(ctx)
	exec := &arrowSearchExecution{cancel: cancel}
	s.streams.add(exec)
	s.conn.streams.add(exec)
	defer func() {
		s.streams.remove(exec)
		s.conn.streams.remove(exec)
		cancel(nil)
	}()
	if s.conn.store.isClosed() {
		return nil, -1, errConnClosed
	}
	e, ps, err := s.arrowSearchSelect()
	if err != nil {
		return nil, -1, err
	}
	rows, types, err := s.paramRows()
	if err != nil {
		return nil, -1, err
	}
	if (rows == nil && ps.NumParams > 0) || (rows != nil && (len(rows) != 1 || len(types) < ps.NumParams)) {
		return nil, -1, errorf(adbc.StatusInvalidArgument, "ARROW.SEARCH requires one bound row with all parameters supplied")
	}
	var params []Value
	if rows != nil {
		params = rows[0]
	}
	plan, err := s.makeArrowSearchPlan(ctx, e, ps.Stmt.(*SelectStmt), params, types)
	if err != nil {
		return nil, -1, err
	}
	if err := cancelled(ctx); err != nil {
		return nil, -1, err
	}
	if plan.empty {
		reader, err := array.NewRecordReader(plan.schema, nil)
		return reader, 0, err
	}
	wire, err := s.conn.leaseArrowSearch(ctx)
	if err != nil {
		return nil, -1, arrowSearchIOError(ctx, err)
	}
	reader, count, err := s.readArrowSearch(ctx, wire, plan)
	s.conn.arrowSearchPool.release(wire, err == nil && ctx.Err() == nil)
	if err != nil || plan.local == nil {
		return reader, count, err
	}
	defer reader.Release()
	return s.finishArrowSearchLocally(ctx, e, params, plan.local, reader)
}

func (s *statementImpl) readArrowSearch(ctx context.Context, wire *arrowSearchWire, p arrowSearchPlan) (array.RecordReader, int64, error) {
	var records []arrow.RecordBatch
	defer func() {
		for _, record := range records {
			record.Release()
		}
	}()
	var count, lastKey int64
	budget := arrowSearchMaxResultBytes
	direction := "ASC"
	if p.desc {
		direction = "DESC"
	}
	for {
		size := int64(min(arrowSearchPageRows, s.stream.rows()))
		if p.pageColumn < 0 {
			size = arrowSearchPageRows // One unsorted request, independent of output batch settings.
		}
		if p.limit >= 0 {
			size = min(size, p.limit-count)
		}
		terms := p.terms
		if count > 0 {
			bound := fmt.Sprintf("@%s:[(%d +inf]", p.pageAttribute, lastKey)
			if p.desc {
				bound = fmt.Sprintf("@%s:[-inf (%d]", p.pageAttribute, lastKey)
			}
			terms = append(slices.Clone(terms), bound)
		}
		query := "*"
		if len(terms) > 0 {
			query = strings.Join(terms, " ")
		}
		args := []string{"ARROW.SEARCH", s.arrowSearch.Storage, s.arrowSearch.Index, query,
			strconv.FormatInt(p.offset, 10), strconv.FormatInt(size, 10), p.pageAttribute, direction}
		payload, err := wire.requestIPC(ctx, append(args, p.args...), min(budget, arrowSearchMaxPageBytes))
		if err != nil {
			return nil, -1, arrowSearchIOError(ctx, err)
		}
		budget -= len(payload)
		record, err := decodeArrowSearchPage(payload, p, size, count > 0, &lastKey, s.conn.Alloc)
		if err != nil {
			return nil, -1, err
		}
		pageRows := int64(0)
		if record != nil {
			pageRows = record.NumRows()
			count += pageRows
			records = append(records, record)
			if p.local != nil && count*int64(p.schema.NumFields()) > arrowSearchMaxLocalCells {
				return nil, -1, errorf(adbc.StatusInvalidData, "ARROW.SEARCH local SQL processing exceeds its cell budget")
			}
		}
		if pageRows < size || p.limit == count {
			break
		}
		if p.pageColumn < 0 {
			return nil, -1, errorf(adbc.StatusNotImplemented, "ARROW.SEARCH filled its first page; specify LIMIT or bind a unique_sort column")
		}
		p.offset = 0
	}
	if err := cancelled(ctx); err != nil {
		return nil, -1, err
	}
	reader, err := array.NewRecordReader(p.schema, records)
	return reader, count, err
}

// Reuse the SQL evaluator for a filter or sort that Query Engine cannot
// execute exactly. The relation is in memory and the executor has no store.
func (s *statementImpl) finishArrowSearchLocally(ctx context.Context, e *executor, params []Value, plan *selectPlan, reader array.RecordReader) (array.RecordReader, int64, error) {
	meta := *plan.meta
	meta.isMem = true
	plan.meta = &meta
	fields := reader.Schema().Fields()
	for reader.Next() {
		record := reader.RecordBatch()
		for i := range int(record.NumRows()) {
			if err := cancelled(ctx); err != nil {
				return nil, -1, err
			}
			row := make(map[string]Value, len(fields))
			for j, field := range fields {
				value, err := valueAt(record.Column(j), i)
				if err != nil {
					return nil, -1, invalidArg(err)
				}
				row[field.Name] = value
			}
			meta.mem = append(meta.mem, row)
		}
	}
	if err := reader.Err(); err != nil {
		return nil, -1, err
	}
	rows, err := e.runSelect(ctx, plan, params)
	if err != nil {
		return nil, -1, err
	}
	if len(rows) == 0 {
		out, err := array.NewRecordReader(resultSchema(plan.columns()), nil)
		return out, 0, err
	}
	out, err := recordsReader(s.conn.Alloc, plan.columns(), rows)
	return out, int64(len(rows)), err
}

func (t *arrowSearchTable) option() string {
	if t == nil {
		return ""
	}
	data, _ := json.Marshal(t)
	return string(data)
}
