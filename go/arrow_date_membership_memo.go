// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"slices"
)

const (
	arrowDateMembershipMemoEntries = 4
	arrowDateMembershipProofTerms  = 64
)

type arrowDateMembershipMemoScope struct {
	snapshot  *snapshotScope
	pin       *snapshotPin
	transport *executionTransport
}

type arrowDateMembershipMemoEntry struct {
	scope arrowDateMembershipMemoScope
	proof []arrowDateMembershipProofTerm
	rows  [][]Value
}

type arrowDateMembershipProofTerm struct {
	op      string
	source  *tableMeta // immutable descriptor from ordinary binding
	column  columnMeta
	literal Literal
}

func (e *executor) arrowDateMembershipMemoScope(ctx context.Context) arrowDateMembershipMemoScope {
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || scope.pin.reader || scope.store != e.store || e.rbac != nil ||
		e.store == nil || e.store.restrictedReader || e.store.hasSharedReadView() {
		return arrowDateMembershipMemoScope{}
	}
	transport, _ := ctx.Value(transportContextKey{}).(*executionTransport)
	return arrowDateMembershipMemoScope{snapshot: scope, pin: scope.pin, transport: transport}
}

func (e *executor) findArrowDateMembership(ctx context.Context, scope arrowDateMembershipMemoScope, proof []arrowDateMembershipProofTerm) [][]Value {
	if len(proof) == 0 {
		return nil
	}
	for _, item := range e.cache.dateMemberships {
		if item.scope == scope && slices.EqualFunc(item.proof, proof, equalArrowDateMembershipProofTerm) &&
			scope.pin.valid(ctx) == nil {
			return item.rows
		}
	}
	return nil
}

func equalArrowDateMembershipProofTerm(a, b arrowDateMembershipProofTerm) bool {
	if a.source == nil || b.source == nil {
		return a == b
	}
	return a.op == b.op && a.column == b.column && a.source.SnapshotAccessID == b.source.SnapshotAccessID &&
		sameSemiTable(a.source, b.source) && reflect.DeepEqual(a.source.SnapshotArrow, b.source.SnapshotArrow)
}

// All sources first passed pureDateMembershipSubquery on their original bound
// plans. Copy only simple physical columns, plain comparisons and nested
// positive memberships, so a later rebind cannot change a memo's meaning.
func arrowDateMembershipProof(sq *Subquery, proof *[]arrowDateMembershipProofTerm) bool {
	p := sq.plan
	col, ok := arrowDateMembershipProofColumn(p.meta, p.items[0].expr)
	if !ok || p.items[0].typ != col.Type || len(*proof) >= arrowDateMembershipProofTerms {
		return false
	}
	*proof = append(*proof, arrowDateMembershipProofTerm{op: "SELECT", source: p.meta, column: col})
	return appendArrowDateMembershipPredicate(p.meta, p.sel.Where, proof)
}

func arrowDateMembershipProofColumn(m *tableMeta, expr Expr) (columnMeta, bool) {
	ref, ok := expr.(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.whole != nil || ref.outerAgg != nil || ref.item != "" || m.SnapshotArrow == nil {
		return columnMeta{}, false
	}
	col, ok := m.column(ref.Name)
	if !ok || col.MissingThrough != 0 || col.Encoding != "" || col.Type.Alias != "" ||
		(col.Type != typeDate && !col.Type.Kind.isInteger()) {
		return columnMeta{}, false
	}
	scale, ok := m.SnapshotArrow.columnScale(col.field())
	return col, ok && scale == 0
}

func appendArrowDateMembershipPredicate(m *tableMeta, expr Expr, proof *[]arrowDateMembershipProofTerm) bool {
	if len(*proof) >= arrowDateMembershipProofTerms {
		return false
	}
	switch expr := expr.(type) {
	case *Subquery:
		col, ok := arrowDateMembershipProofColumn(m, expr.X)
		if !ok || expr.Op != "" {
			return false
		}
		*proof = append(*proof, arrowDateMembershipProofTerm{op: "IN", column: col})
		return arrowDateMembershipProof(expr, proof)
	case *Binary:
		if expr.nested || expr.keyDemand || expr.ramFactDemand || expr.starRangeDemand || expr.localJoinDisjunction {
			return false
		}
		switch expr.Op {
		case "AND", "OR":
			*proof = append(*proof, arrowDateMembershipProofTerm{op: expr.Op})
			return appendArrowDateMembershipPredicate(m, expr.L, proof) &&
				appendArrowDateMembershipPredicate(m, expr.R, proof)
		case "=":
			ref, _, rhs, ok := comparison(expr)
			if !ok {
				return false
			}
			col, ok := arrowDateMembershipProofColumn(m, ref)
			literal, typed := rhs.(*Literal)
			if !ok || !typed || literal.V.Null {
				return false
			}
			typ := literal.V.T
			if typ != typeDate && !(typ.Kind.isInteger() && typ.Alias == "") && !(literal.Unknown && typ == typeString) {
				return false
			}
			*proof = append(*proof, arrowDateMembershipProofTerm{op: "=", column: col, literal: *literal})
			return true
		}
	}
	return false
}
