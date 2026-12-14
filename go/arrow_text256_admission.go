// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

const text256AdmissionOption = "REDIS_ARROW_TEXT256_JOIN_ADMISSION_TRACE"

const (
	text256WhereReady = 1 << iota
	text256StarEntered
	text256JoinEntered
	text256ScopeReady
	text256SourcesReady
	text256ChoiceReady
	text256FixedFilterReady
	text256FixedGroupsReady
	text256FixedReductionReady
	text256FieldsReady
	text256ProgramReady
	text256V4Selected
	text256PrepareSent
	text256PrepareReturned
)

const (
	text256WhereErr = iota + 1
	text256WhereShape
	text256GateOff
	text256UnsupportedConnection
	text256JoinShape
	text256MissingMulti
	text256SourceIneligible
	text256JoinOrder
	text256FixedShape
	text256FixedFilter
	text256FixedGroup
	text256FixedRepresentative
	text256FixedReduction
	text256FieldIdentity
	text256FieldMissing
	text256FieldScale
	text256JoinBind
	text256PrepareBuild
	text256PrepareUnknown
	text256PrepareDenied
	text256PrepareFailed
	text256MissingModule
	text256MissingV4
)

type text256AdmissionContextKey struct{}

type text256Admission struct {
	plan                *selectPlan
	mask, refusal, slot int
}

func text256AdmissionFor(ctx context.Context, plan *selectPlan) *text256Admission {
	if ctx != nil {
		if trace, _ := ctx.Value(text256AdmissionContextKey{}).(*text256Admission); trace != nil && trace.plan == plan {
			return trace
		}
	}
	return nil
}

func (t *text256Admission) mark(bit int) {
	if t != nil {
		t.mask |= bit
	}
}

func (t *text256Admission) refuse(reason, slot int) {
	if t != nil && t.refusal == 0 {
		t.refusal, t.slot = reason, slot
	}
}
