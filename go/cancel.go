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
	"errors"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Cancelling a statement (AdbcStatementCancel) cancels the context its
// execution runs with. go-redis notices at the statement's next command;
// the work the driver does in memory (filtering, joins, aggregates, window
// functions, sorts, generate_series) checks the context in its row loops,
// with cancelled, at every row. That costs one atomic load (cancelCtx.Err)
// per row, next to the map a row is. Query sorts also check every 256
// comparisons and abort before publishing their private working results.

// cancelEvery is how many values the generate_series loops make between
// checks of the context, as they do little else.
const cancelEvery = 4096

// cancelled returns nil until ctx is done, then the error the statement
// fails with: CANCELLED, or TIMEOUT once a deadline the Go caller gave it
// has passed. A stream closed with an error (closeWith) fails with that.
// A nil ctx (an expression evaluated outside a statement) is never done.
func cancelled(ctx context.Context) error {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	var ae adbc.Error
	if errors.As(context.Cause(ctx), &ae) {
		return ae
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return codeStateErrorf(adbc.StatusTimeout, stateQueryCanceled, "the query timed out")
	}
	return stateErrorf(stateQueryCanceled, "the query was cancelled")
}

// poolErr is the error a pool of workers stopped with, once they have all
// returned. pool is the pool's context, made from ctx (the statement's) with
// context.WithCancelCause; a worker that fails cancels it with its error.
// poolErr is nil while pool is not done, and the worker's error when one
// cancelled it first. Otherwise the cause is a bare context error, and
// poolErr is what cancelled reports for ctx — TIMEOUT or CANCELLED with
// SQLSTATE 57014, or a cause closeWith set — or, while ctx itself is not
// done, for pool. Never the bare context error: once the statement's
// deadline passes, context.Cause(pool) is context.DeadlineExceeded, which
// reached callers as UNKNOWN without a SQLSTATE (#696).
func poolErr(ctx, pool context.Context) error {
	if pool.Err() == nil {
		return nil
	}
	cause := context.Cause(pool)
	if cause != nil && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	return cancelled(pool)
}

// callerStopped is err with a stopped caller's context error, bare or as
// go-redis returns it, made CANCELLED or TIMEOUT with SQLSTATE 57014
// (wrapRedis). It is for boundaries whose internals pass Redis errors on
// unchanged. Every other error is returned as it is: adbc.Error values,
// direct native replies, goredis.Nil and uncertain transport errors keep the
// type their callers classify. An operation error keeps its handle.
func callerStopped(err error, prefix string) error {
	if _, stopped := ctxStatus(err); !stopped {
		return err
	}
	var ae adbc.Error
	if errors.As(err, &ae) {
		return err
	}
	var oe *SnapshotOperationError
	if errors.As(err, &oe) {
		return &SnapshotOperationError{Handle: oe.Handle, Err: callerStopped(oe.Err, prefix)}
	}
	return wrapRedis(err, prefix)
}

// ctxStatus is the status of an error caused by a done context, as go-redis
// returns one: CANCELLED or TIMEOUT. A socket timeout isn't one
// (os.ErrDeadlineExceeded): it stays an IO error (see timeout.go).
func ctxStatus(err error) (adbc.Status, bool) {
	switch {
	case errors.Is(err, context.Canceled):
		return adbc.StatusCancelled, true
	case errors.Is(err, context.DeadlineExceeded):
		return adbc.StatusTimeout, true
	}
	return 0, false
}

// callerStopStatus is CANCELLED or TIMEOUT when err reports a stopped caller:
// a context error, or an adbc.Error with that status.
func callerStopStatus(err error) (adbc.Status, bool) {
	var ae adbc.Error
	if errors.As(err, &ae) {
		return ae.Code, ae.Code == adbc.StatusCancelled || ae.Code == adbc.StatusTimeout
	}
	return ctxStatus(err)
}

// Closing an owner can interrupt Redis with context.Canceled. Preserve the
// InvalidState cause while retaining the command's diagnostic/outcome details.
// In particular, an IO error for indeterminate publication is never replaced.
func executionCloseError(ctx context.Context, err error) error {
	var original, cause adbc.Error
	if !errors.As(err, &original) || original.Code != adbc.StatusCancelled ||
		!errors.As(cancelled(ctx), &cause) || cause.Code != adbc.StatusInvalidState {
		return err
	}
	original.Code, original.SqlState = cause.Code, cause.SqlState
	original.Msg = cause.Msg + "; " + original.Msg
	return original
}
