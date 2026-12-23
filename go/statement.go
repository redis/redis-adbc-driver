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
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

func asAdbc(err error, target *adbc.Error) bool { return errors.As(err, target) }

type statementImpl struct {
	statementTimeout                 *time.Duration
	operationAction, operationHandle string
	undoHandle                       string
	operationRetention               time.Duration
	executionBackend                 string
	cudaDevice                       int
	gpuMetrics                       *gpuMetrics
	resultLayouts                    resultLayouts
	extensionPolicy                  string
	streamRequired                   bool
	driverbase.StatementImplBase

	conn       *connectionImpl
	query      string
	substrait  *subPlan
	subResults streams
	parsed     []ParsedStmt
	ingest     driverbase.BulkIngestOptions

	// indexColumns restricts which columns bulk ingest indexes (nil = all
	// indexable columns).
	indexColumns    map[string]bool
	unmanagedSource *unmanagedIngestSource
	liveSource      *unmanagedIngestSource
	// aggPushdown overrides the connection's aggregate pushdown mode.
	aggPushdown     string
	diagnosticsFile string
	// diagnosticsSet records an explicit statement value, which replaces the
	// connection's diagnostics directory; "" then turns diagnostics off.
	diagnosticsSet bool
	// diagOpts are the opt-in diagnostics aids (#760), from the connection
	// unless set here.
	diagOpts diagnosticsOptions
	// stream is adbc.redis.stream_results and stream_batch_rows, from the
	// connection unless set here.
	stream streamSettings
	// streams are the statement's results being streamed, which Cancel
	// closes.
	streams         streams
	ipc             ipcSettings
	arrowSearch     *arrowSearchTable
	scanWithArrow   bool
	arrowCompute    bool
	arrowComputeSet bool // an explicit false also disables automatic Arrow read optimizations
	scanMetrics     *arrowHashScanMetrics

	// Bound parameters (or ingest data).
	params                  array.RecordReader
	closed                  bool
	partitionSnapshotID     string
	partitionCount          int
	partitionSourceMode     string
	partitionStrategyName   string
	incremental             bool
	partitionScanCap        int64
	partitionExecution      *incrementalPartitions
	retainedMode            string
	retainedTTL             time.Duration
	retainedExecutionLimits retainedExecutionLimits
	truncateAdopted         bool
}

var (
	_ driverbase.StatementImpl     = (*statementImpl)(nil)
	_ driverbase.StatementCanceler = (*statementImpl)(nil)
)

func (s *statementImpl) Base() *driverbase.StatementImplBase { return &s.StatementImplBase }

func (s *statementImpl) GetOption(ctx context.Context, key string) (string, error) {
	switch key {
	case OptionStringOperationAction, OptionStringOperationHandle, OptionStringOperationStatus, OptionIntOperationRetention:
		return s.operationOption(ctx, key)
	case OptionStringUndoHandle:
		return s.undoHandle, nil
	}
	switch key {
	case OptionStringStatementTimeout:
		if s.statementTimeout != nil {
			return formatTimeout(*s.statementTimeout), nil
		}
		return formatTimeout(s.conn.sess.statementTimeout()), nil
	case OptionStringIngestLiveSource:
		if s.liveSource == nil {
			return "", nil
		}
		b, err := json.Marshal(s.liveSource)
		return string(b), err
	case OptionStringIngestUnmanagedSource:
		if s.unmanagedSource == nil {
			return "", nil
		}
		b, err := json.Marshal(s.unmanagedSource)
		return string(b), err
	case OptionStringExecutionBackend:
		if s.executionBackend == "" {
			return "cpu", nil
		}
		return s.executionBackend, nil
	case OptionIntCUDADevice:
		return strconv.Itoa(s.cudaDevice), nil
	case OptionStringGPUMetrics:
		return s.gpuMetrics.json(), nil
	case OptionStringStreamRequired:
		return strconv.FormatBool(s.streamRequired), nil
	case OptionStringExtensionPolicy:
		if s.extensionPolicy == "" {
			return "reject", nil
		}
		return s.extensionPolicy, nil
	case OptionStringResultLayouts:
		b, _ := json.Marshal(s.resultLayouts)
		if s.resultLayouts == nil {
			return "{}", nil
		}
		return string(b), nil
	case OptionStringArrowScanMetrics:
		return s.scanMetrics.json(), nil
	case OptionStringArrowCompute:
		return strconv.FormatBool(s.arrowCompute), nil
	case OptionStringScanTransport:
		if s.scanWithArrow || s.conn.directArrowBackend() {
			return "arrow", nil
		}
		return "native", nil
	case OptionStringArrowSearchTable:
		return s.arrowSearch.option(), nil
	case OptionStringIPCInput, OptionStringIPCOutput, OptionStringIPCFormat:
		return s.ipc.get(key), nil
	case OptionStringPartitionSnapshotID:
		return s.partitionSnapshotID, nil
	case OptionStringPartitionResultMode:
		return s.resultMode(), nil
	case OptionStringPartitionSourceMode:
		return s.sourcePartitionMode(), nil
	case OptionIntPartitionResultTTL:
		return strconv.FormatInt(int64(s.resultTTL()/time.Second), 10), nil
	case OptionStringPartitionExecutionLimits:
		return retainedJSON(s.executionLimits()), nil
	case OptionStringPartitionStrategy:
		return s.partitionStrategy(), nil
	case OptionIntPartitionScanCap:
		return strconv.FormatInt(s.partitionScanCap, 10), nil
	case OptionStringIncremental:
		return strconv.FormatBool(s.incremental), nil
	case OptionIntPartitionCount:
		return strconv.Itoa(s.partitions()), nil
	case OptionStringTruncateAdopted:
		return strconv.FormatBool(s.truncateAdopted), nil
	case OptionStringIngestIndexColumns:
		if s.indexColumns == nil {
			return "*", nil
		}
		names := make([]string, 0, len(s.indexColumns))
		for n := range s.indexColumns {
			names = append(names, n)
		}
		slices.Sort(names)
		return strings.Join(names, ","), nil
	case OptionStringAggregatePushdown:
		if s.aggPushdown != "" {
			return s.aggPushdown, nil
		}
		return s.conn.pushdown, nil
	case OptionStringExecutionDiagnosticsFile:
		return s.diagnosticsFile, nil
	case OptionIntExecutionDiagnosticsStages, OptionStringExecutionHeapProfileDir:
		v, _ := s.diagOpts.get(key)
		return v, nil
	case OptionStringStreamResults, OptionIntStreamBatchRows, OptionIntStreamBatchBytes:
		return s.stream.get(key), nil
	}
	return s.StatementImplBase.GetOption(ctx, key)
}

func (s *statementImpl) GetOptionInt(ctx context.Context, key string) (int64, error) {
	if key == OptionIntOperationRetention {
		value, err := operationRetention(s.operationRetention)
		return value.Milliseconds(), err
	}
	if key == OptionIntCUDADevice {
		return int64(s.cudaDevice), nil
	}
	if key == OptionIntPartitionResultTTL {
		return int64(s.resultTTL() / time.Second), nil
	}
	if key == OptionIntPartitionScanCap {
		return s.partitionScanCap, nil
	}
	if key == OptionIntPartitionCount {
		return int64(s.partitions()), nil
	}
	if key == OptionIntStreamBatchBytes {
		return s.stream.batchBytes, nil
	}
	if key == OptionIntStreamBatchRows {
		return int64(s.stream.rows()), nil
	}
	if key == OptionIntExecutionDiagnosticsStages {
		return int64(s.diagOpts.stages), nil
	}
	return s.StatementImplBase.GetOptionInt(ctx, key)
}

func (s *statementImpl) SetOptionInt(ctx context.Context, key string, value int64) error {
	if key == OptionIntOperationRetention {
		if err := s.checkOpen(); err != nil {
			return err
		}
		if value < 120000 || value > 86400000 {
			return errorf(adbc.StatusInvalidArgument, "operation retention must be 120000..86400000 milliseconds")
		}
		s.operationRetention = time.Duration(value) * time.Millisecond
		return nil
	}
	if key == OptionIntCUDADevice {
		return s.SetOption(ctx, key, strconv.FormatInt(value, 10))
	}
	if key == OptionIntPartitionCount || key == OptionIntPartitionScanCap || key == OptionIntPartitionResultTTL ||
		key == OptionIntExecutionDiagnosticsStages {
		return s.SetOption(ctx, key, strconv.FormatInt(value, 10))
	}
	if key == OptionIntStreamBatchRows || key == OptionIntStreamBatchBytes {
		if err := s.checkOpen(); err != nil {
			return err
		}
		return s.stream.set(key, strconv.FormatInt(value, 10))
	}
	return s.StatementImplBase.SetOptionInt(ctx, key, value)
}

func (s *statementImpl) executor() *executor {
	e := s.conn.executor()
	e.gpuRequested = s.executionBackend == "cuda"
	e.cudaDevice = s.cudaDevice
	e.gpuMetrics = s.gpuMetrics
	e.truncateAdopted = s.truncateAdopted
	if s.aggPushdown != "" {
		e.pushdown = s.aggPushdown
	}
	if e.gpuRequested {
		e.pushdown = PushdownNone
	}
	return e
}

func (s *statementImpl) checkOpen() error {
	if s.closed {
		return errorf(adbc.StatusInvalidState, "statement is closed")
	}
	return nil
}

func (s *statementImpl) clearParams() {
	if s.params != nil {
		s.params.Release()
		s.params = nil
	}
}

// Cancel ends the statement's streamed results (see stream.go), deleting
// their cursors: reading one then fails with CANCELLED. A Next under way
// returns once the cursor page it reads arrives. AdbcStatementCancel calls
// Cancel, from any thread, after it cancels a query still executing; so
// Cancel touches nothing but s.streams.
func (s *statementImpl) Cancel(ctx context.Context) error {
	if s.streams.closeAll(stateErrorf(stateQueryCanceled, "the query was cancelled")) == 0 {
		return errorf(adbc.StatusInvalidState, "no query or result to cancel")
	}
	return nil
}

func (s *statementImpl) Close(ctx context.Context) error {
	if s.closed {
		return errorf(adbc.StatusInvalidState, "statement already closed")
	}
	s.closed = true
	s.subResults.closeAll(errorf(adbc.StatusInvalidState, "statement is closed"))
	s.substrait = nil
	s.clearParams()
	s.partitionExecution = nil
	return nil
}

func (s *statementImpl) SetOption(ctx context.Context, key, val string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	switch key {
	case OptionStringArrowCompute:
		if val != "true" && val != "false" {
			return errorf(adbc.StatusInvalidArgument, "%s must be true or false", key)
		}
		s.arrowCompute, s.arrowComputeSet = val == "true", true
		return nil
	case OptionStringScanTransport:
		if val != "native" && val != "arrow" {
			return errorf(adbc.StatusInvalidArgument, "scan_transport must be native or arrow")
		}
		if val == "native" && s.conn.directArrowBackend() {
			return errorf(adbc.StatusInvalidArgument, "native scan transport requires the native database backend")
		}
		s.scanWithArrow = val == "arrow"
		return nil
	case OptionStringArrowSearchTable:
		table, err := parseArrowSearchTable(val)
		if err != nil {
			return err
		}
		s.arrowSearch = table
		s.parsed, s.partitionExecution = nil, nil
		return nil
	case OptionStringStatementTimeout:
		d, err := parseTimeout(key, val)
		if err != nil {
			return err
		}
		s.statementTimeout = &d
		return nil
	case OptionStringIngestLiveSource:
		cfg, err := parseLiveIngestSource(val)
		if err != nil {
			return err
		}
		s.liveSource = cfg
		return nil
	case OptionStringIngestUnmanagedSource:
		cfg, err := parseUnmanagedIngestSource(val)
		if err != nil {
			return err
		}
		s.unmanagedSource = cfg
		return nil
	case OptionStringOperationAction:
		switch val {
		case "", "prepare", "status", "resume", "abort", "commit_with_undo", "undo":
			s.operationAction = val
			return nil
		}
		return errorf(adbc.StatusInvalidArgument, "operation_action must be prepare, status, resume, abort, commit_with_undo, undo or empty")
	case OptionStringOperationHandle:
		if val != "" && !snapshotMetadataID(val) && !validRollingUndoHandle(val) {
			return errorf(adbc.StatusInvalidArgument, "invalid operation handle")
		}
		s.operationHandle = val
		return nil
	case OptionIntOperationRetention:
		value, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			return errorf(adbc.StatusInvalidArgument, "invalid operation retention")
		}
		return s.SetOptionInt(ctx, key, value)
	case OptionStringOperationStatus:
		return errorf(adbc.StatusInvalidArgument, "operation status is read-only")
	case OptionStringUndoHandle:
		return errorf(adbc.StatusInvalidArgument, "undo handle is read-only")
	case OptionStringExecutionBackend, OptionIntCUDADevice:
		return s.setGPUOption(key, val)
	case OptionStringStreamRequired:
		on, err := parseStreamResults(val)
		if err != nil {
			return err
		}
		s.streamRequired = on
		s.partitionExecution = nil
		return nil
	case OptionStringExtensionPolicy:
		if val != "reject" && val != "storage" {
			return errorf(adbc.StatusInvalidArgument, "extension_policy must be reject or storage")
		}
		// ExecuteSchema may have prepared a storage view without consuming it.
		// A policy change must re-check the original extension schema.
		if val != s.extensionPolicy {
			if r, ok := s.params.(*extensionInputReader); ok {
				original := r.source
				original.Retain()
				r.Release()
				s.params = original
			}
		}
		s.extensionPolicy = val
		s.partitionExecution = nil
		return nil
	case OptionStringResultLayouts:
		layouts, err := parseResultLayouts(val)
		if err != nil {
			return err
		}
		s.resultLayouts = layouts
		s.partitionExecution = nil
		return nil
	case OptionStringIPCInput, OptionStringIPCOutput, OptionStringIPCFormat:
		return s.ipc.set(key, val)
	case OptionStringPartitionResultMode:
		if val != "live" && val != "retained" {
			return errorf(adbc.StatusInvalidArgument, "partition_result_mode must be live or retained")
		}
		s.retainedMode = val
		s.partitionExecution = nil
		return nil
	case OptionStringPartitionSourceMode:
		if val != "managed" && val != "unmanaged" && val != "live_hash" {
			return errorf(adbc.StatusInvalidArgument, "%s must be managed, unmanaged or live_hash", key)
		}
		s.partitionSourceMode = val
		s.partitionExecution = nil
		return nil
	case OptionIntPartitionResultTTL:
		seconds, err := strconv.ParseInt(val, 10, 64)
		if err != nil || seconds < 1 || seconds > 86400 {
			return errorf(adbc.StatusInvalidArgument, "partition_result_ttl must be 1 through 86400 seconds")
		}
		s.retainedTTL = time.Duration(seconds) * time.Second
		s.partitionExecution = nil
		return nil
	case OptionStringPartitionExecutionLimits:
		limits := defaultRetainedExecutionLimits()
		if err := retainedDecodeOptions(val, &limits); err != nil {
			return err
		}
		if !limits.valid() {
			return errorf(adbc.StatusInvalidArgument, "invalid retained coordinator limits")
		}
		s.retainedExecutionLimits = limits
		s.partitionExecution = nil
		return nil
	case OptionStringPartitionStrategy:
		if val != "rowid" && val != "balanced" {
			return errorf(adbc.StatusInvalidArgument, "%s must be rowid or balanced", key)
		}
		s.partitionStrategyName = val
		s.partitionExecution = nil
		return nil
	case OptionIntPartitionScanCap:
		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil || n < 0 || n > 1<<31 {
			return errorf(adbc.StatusInvalidArgument, "%s must be between 0 and 2147483648", key)
		}
		s.partitionScanCap = n
		s.partitionExecution = nil
		return nil
	case OptionStringIncremental:
		if val != "true" && val != "false" {
			return errorf(adbc.StatusInvalidArgument, "%s must be true or false", key)
		}
		s.incremental = val == "true"
		s.partitionExecution = nil
		return nil
	case OptionIntPartitionCount:
		n, err := parsePartitionCount(val)
		if err != nil {
			return err
		}
		s.partitionExecution = nil
		s.partitionCount = n
		return nil
	case adbc.OptionKeyIngestTargetTable:
		s.substrait = nil
		s.partitionExecution = nil
		s.query, s.parsed = "", nil
	case OptionStringTruncateAdopted:
		if val != "true" && val != "false" {
			return errorf(adbc.StatusInvalidArgument, "invalid %s %q (want true or false)", key, val)
		}
		s.truncateAdopted = val == "true"
		return nil
	case OptionStringIngestIndexColumns:
		if val == "" || val == "*" {
			s.indexColumns = nil
			return nil
		}
		s.indexColumns = map[string]bool{}
		for _, name := range strings.Split(val, ",") {
			if name = strings.TrimSpace(name); name != "" {
				s.indexColumns[name] = true
			}
		}
		return nil
	case OptionStringAggregatePushdown:
		if err := validatePushdown(val); err != nil {
			return err
		}
		s.aggPushdown = val
		return nil
	case OptionStringExecutionDiagnosticsFile:
		s.diagnosticsFile, s.diagnosticsSet = val, true
		return nil
	case OptionIntExecutionDiagnosticsStages, OptionStringExecutionHeapProfileDir:
		_, err := s.diagOpts.set(key, val)
		return err
	case OptionStringStreamResults, OptionIntStreamBatchRows, OptionIntStreamBatchBytes:
		return s.stream.set(key, val)
	}
	handled, err := s.ingest.SetOption(&s.ErrorHelper, key, val)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	return s.StatementImplBase.SetOption(ctx, key, val)
}

func (s *statementImpl) SetSqlQuery(ctx context.Context, query string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	s.partitionExecution = nil
	// DBAPI clients may set the same SQL text before every execution. Reuse
	// only its syntax tree; catalog binding, types and plans are still resolved
	// under the execution's fresh snapshot. Parameters must still be cleared.
	if s.query != query || s.substrait != nil {
		s.parsed = nil
	}
	s.query = query
	s.substrait = nil
	s.ingest.TableName = ""
	s.clearParams()
	return nil
}

func (s *statementImpl) parse() ([]ParsedStmt, error) {
	if s.parsed != nil {
		return s.parsed, nil
	}
	if s.query == "" {
		return nil, errorf(adbc.StatusInvalidState, "no query has been set")
	}
	parsed, err := ParseScript(s.query)
	if err != nil {
		return nil, invalidArg(err)
	}
	s.parsed = parsed
	return parsed, nil
}

func (s *statementImpl) Prepare(ctx context.Context) error {
	if err := s.checkExecution(); err != nil {
		return err
	}
	if s.arrowSearch != nil {
		_, _, err := s.arrowSearchSelect()
		return err
	}
	if s.ingest.TableName != "" {
		return nil
	}
	if s.substrait != nil {
		_, err := s.subSchema(ctx)
		return err
	}
	_, err := s.parse()
	return err
}

func (s *statementImpl) SetSubstraitPlan(ctx context.Context, plan []byte) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	p, err := decodeSubstrait(ctx, plan)
	if err != nil {
		return err
	}
	if _, err := s.bindSubstraitMetadata(ctx, p); err != nil {
		return subError(err, "metadata")
	}
	s.substrait = p
	s.query = ""
	s.parsed = nil
	s.ingest.TableName = ""
	s.partitionExecution = nil
	s.clearParams()
	return nil
}

func (s *statementImpl) Bind(ctx context.Context, values arrow.RecordBatch) error {
	if s.substrait != nil {
		return subUnsupported("parameters")
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	s.partitionExecution = nil
	s.clearParams()
	// The reader retains the batch; the caller keeps (and releases) its own
	// reference.
	rdr, err := array.NewRecordReader(values.Schema(), []arrow.RecordBatch{values})
	if err != nil {
		return errorf(adbc.StatusInvalidArgument, "failed to bind: %v", err)
	}
	s.params = rdr
	return nil
}

func (s *statementImpl) BindStream(ctx context.Context, stream array.RecordReader) error {
	if s.substrait != nil {
		return subUnsupported("parameters")
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	s.partitionExecution = nil
	// Keep the caller's reference independent, including when rebinding the
	// same reader. A nil stream unbinds parameters per the Go ADBC contract.
	if stream != nil {
		stream.Retain()
	}
	s.clearParams()
	s.params = stream
	return nil
}

// GetParameterSchema describes the statement's parameters, in order: $1,
// $2, … and ? numbered as they appear. A parameter's type is the one it is
// used as (see params.go), or NULL if it can't be told; names are empty.
func (s *statementImpl) GetParameterSchema(ctx context.Context) (*arrow.Schema, error) {
	if s.arrowSearch == nil && s.substrait != nil {
		return arrow.NewSchema(nil, nil), s.checkOpen()
	}
	if err := s.checkExecution(); err != nil {
		return nil, err
	}
	var e *executor
	var parsed []ParsedStmt
	if s.arrowSearch != nil {
		executor, ps, err := s.arrowSearchSelect()
		if err != nil {
			return nil, err
		}
		e, parsed = executor, []ParsedStmt{ps}
	} else {
		if err := s.registerForeignReferences(ctx); err != nil {
			return nil, err
		}
		snapshotCtx, pin, err := s.conn.store.acquireSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		defer pin.release()
		ctx = snapshotCtx
		if s.ingest.TableName != "" {
			return nil, errorf(adbc.StatusInvalidState, "a bulk ingest has no parameters")
		}
		parsed, err = s.parse()
		if err != nil {
			return nil, err
		}
		e = s.executor()
	}
	types, err := e.parameterTypes(ctx, parsed)
	if err != nil {
		return nil, err
	}
	fields := make([]arrow.Field, len(types))
	for i, t := range types {
		fields[i] = arrowField("", t, true)
	}
	return arrow.NewSchema(fields, nil), nil
}

// paramRows drains the bound parameters into rows of values. It returns nil
// (not an empty slice) when nothing is bound.
func (s *statementImpl) paramRows() ([][]Value, []ColType, error) {
	if s.params == nil {
		return nil, nil, nil
	}
	defer s.clearParams()
	if err := s.prepareExtensionInput(); err != nil {
		return nil, nil, err
	}
	schema := s.params.Schema()
	types := make([]ColType, schema.NumFields())
	for i, f := range schema.Fields() {
		t, err := colTypeFromField(f)
		if err != nil {
			return nil, nil, errorf(adbc.StatusNotImplemented, "parameter %d: %v", i+1, err)
		}
		if f.Type.ID() == arrow.NULL {
			t = typeNull
		}
		types[i] = t
	}
	rows := [][]Value{}
	for s.params.Next() {
		rec := s.params.RecordBatch()
		if err := validateInputRecord(rec); err != nil {
			return nil, nil, errorf(adbc.StatusInvalidArgument, "invalid Arrow parameters: %v", err)
		}
		for r := 0; r < int(rec.NumRows()); r++ {
			row := make([]Value, rec.NumCols())
			for c := 0; c < int(rec.NumCols()); c++ {
				v, err := valueAt(rec.Column(c), r)
				if err == nil && types[c].Kind.isJSON() {
					v, err = coerceJSON(v, types[c])
				}
				if err != nil {
					return nil, nil, wrapErr(adbc.StatusInvalidArgument, err, "parameter "+strconv.Itoa(c+1))
				}
				row[c] = v
			}
			rows = append(rows, row)
		}
	}
	if err := s.params.Err(); err != nil && !errors.Is(err, io.EOF) {
		var ae adbc.Error
		if errors.As(err, &ae) {
			return nil, nil, err
		}
		return nil, nil, errorf(adbc.StatusIO, "failed to read parameters: %v", err)
	}
	return rows, types, nil
}

// run executes every statement of the script, once per bound parameter row.
// With stream set, the result of a query may be a stream (see stream.go):
// that of a single statement run at most once.
func (s *statementImpl) run(ctx context.Context, stream bool) (result execResult, resultErr error) {
	if err := s.checkExecution(); err != nil {
		return execResult{}, err
	}
	ctx, transport := s.conn.executionContext(ctx, &s.streams, &s.conn.streams)
	if transport != nil {
		defer func() {
			if resultErr == nil && result.stream != nil {
				result.stream = transport.reader(result.stream)
			} else {
				transport.finish()
			}
		}()
	}
	// Preserve a Close cause on context-canceled command failures without
	// replacing unknown-outcome errors or downgrading a successful publication.
	defer func() {
		resultErr = executionCloseError(ctx, resultErr)
		if resultErr != nil {
			s.conn.sess.failSQLBlock()
		}
	}()
	ctx = s.conn.packedHashWritesContext(s.statementTimeoutContext(ctx))
	parsed, err := s.parse()
	if err != nil {
		return execResult{}, err
	}
	request := snapshotOperationRequestOf(ctx)
	if request != nil && request.Undo {
		if len(parsed) != 1 || dmlTarget(parsed[0].Stmt) == nil {
			return execResult{}, snapshotUndoUnsupported()
		}
		for _, cte := range statementWith(parsed[0].Stmt) {
			if cte.Statement != nil {
				return execResult{}, snapshotUndoUnsupported()
			}
		}
	}
	var selectStatement bool
	if len(parsed) == 1 {
		_, selectStatement = parsed[0].Stmt.(*SelectStmt)
	}
	if request == nil && !selectStatement {
		ctx = context.WithValue(ctx, rollingUndoHandleKey{}, &s.undoHandle)
	}
	if s.scanWithArrow && !selectStatement {
		return execResult{}, errorf(adbc.StatusNotImplemented, "Arrow scan transport requires one SQL SELECT")
	}
	if s.scanWithArrow || (selectStatement && s.conn.directArrowBackend() && !s.conn.store.hasSharedReadView()) {
		s.scanMetrics = &arrowHashScanMetrics{}
		ctx = context.WithValue(ctx, arrowHashScanKey{}, s.conn)
		ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, s.scanMetrics)
		compute := s.conn.store.arrowFeatureAvailable(arrowFeatureCompute)
		segments := s.conn.store.arrowFeatureAvailable(arrowFeatureSegments)
		if (compute || segments) && (s.arrowCompute || s.conn.directArrowBackend() && !s.arrowComputeSet) {
			ctx = context.WithValue(ctx, arrowReadDefaultsKey{}, true)
			ctx = withSegmentFusion(ctx)
		}
		_, pointKey := simplePointSelect(parsed[0].Stmt)
		fastest := (!s.arrowComputeSet || s.arrowCompute) && pointKey == "" && s.conn.directArrowBackend() &&
			s.conn.rbac == nil && s.conn.store.fastestArrowProfile()
		if fastest {
			ctx = context.WithValue(ctx, fastestArrowOptimizationsKey{}, true)
		}
		automatic := compute && fastest && !s.arrowComputeSet
		if automatic {
			ctx = context.WithValue(ctx, automaticArrowComputeKey{}, true)
		}
		if compute && (s.arrowCompute || automatic) {
			ctx = context.WithValue(ctx, arrowComputeKey{}, true)
			ctx = context.WithValue(ctx, arrowHashWindowKey{}, &arrowHashWindow{
				ctx: ctx, queues: make(map[arrowWindowGroup][]arrowWindowJob),
			})
		}
	}

	if err := s.registerForeignReferences(ctx); err != nil {
		return execResult{}, err
	}
	s.gpuMetrics = nil
	if s.executionBackend == "cuda" {
		if len(parsed) != 1 {
			return execResult{}, errorf(adbc.StatusNotImplemented, "CUDA requires one SELECT")
		}
		sel, ok := parsed[0].Stmt.(*SelectStmt)
		if !ok || sel.From == nil || sel.FromSelect != nil || len(sel.Joins) != 0 || len(sel.With) != 0 || sel.SetOp != nil {
			return execResult{}, errorf(adbc.StatusNotImplemented, "CUDA requires one SELECT from a physical table")
		}
		s.gpuMetrics = &gpuMetrics{}
	}
	if snapshotOperationRequestOf(ctx) != nil && len(parsed) != 1 {
		return execResult{}, errorf(adbc.StatusInvalidArgument, "operation preparation requires one SQL statement")
	}
	paramRows, paramTypes, err := s.paramRows()
	if err != nil {
		return execResult{}, err
	}
	if snapshotOperationRequestOf(ctx) != nil && len(paramRows) > 1 {
		return execResult{}, errorf(adbc.StatusInvalidArgument, "operation preparation accepts at most one parameter row")
	}
	exec := s.executor()
	op, _ := ctx.Value(usageOperationContextKey{}).(*usageOperation)
	if op != nil {
		exec.diagnostics = &executionDiagnostics{metricsOnly: true}
	}
	s.conn.workerGrant.Store(0)
	finishDiagnostics := exec.startDiagnostics(statementDiagnosticsPath(s, time.Now()), s.conn.clientCfg, s.diagOpts)
	defer func() { finishDiagnostics(resultErr) }()
	if op != nil {
		op.diagnostics, op.metrics = exec.diagnostics, exec.aggregateMetrics
	}
	if exec.diagnostics != nil {
		ctx = context.WithValue(ctx, diagnosticsContextKey{}, exec.diagnostics)
	}
	// A script of several statements is one transaction for SET LOCAL, as
	// in Postgres; what it set ends with it unless a BEGIN is open.
	exec.script = len(parsed) > 1
	defer exec.sess.endScript()
	var so *streamOpts
	if s.streamRequired && (!stream || s.stream.off || len(parsed) != 1 || len(paramRows) > 1) {
		return execResult{}, errorf(adbc.StatusInvalidArgument, "stream_required needs ExecuteQuery, stream_results=true, one SELECT and at most one parameter row")
	}
	if stream && !s.stream.off && len(parsed) == 1 && len(paramRows) <= 1 {
		so = &streamOpts{required: s.streamRequired, batchRows: s.stream.rows(), batchBytes: s.stream.batchBytes, mem: s.conn.Alloc, owners: []*streams{&s.conn.streams, &s.streams}}
	}
	var last execResult
	for _, ps := range parsed {
		if paramRows == nil {
			if ps.NumParams > 0 {
				return execResult{}, errorf(adbc.StatusInvalidState, "query has %d parameter(s) but none are bound", ps.NumParams)
			}
			last, err = exec.execute(ctx, ps, nil, nil, so)
			if err != nil {
				return execResult{}, err
			}
			continue
		}
		if len(paramTypes) < ps.NumParams {
			return execResult{}, errorf(adbc.StatusInvalidArgument, "query has %d parameter(s) but %d are bound", ps.NumParams, len(paramTypes))
		}
		combined := execResult{affected: 0}
		_, isShow := ps.Stmt.(*ShowStmt)
		_, isSelect := ps.Stmt.(*SelectStmt)
		if (isSelect || isShow || hasReturning(ps.Stmt)) && (!exec.store.snapshots || len(paramRows) == 0) {
			// Establish the result schema even when no rows are bound.
			exec.cache = newExecCache()
			exec.paramTypes = paramTypes
			if len(paramRows) > 0 {
				exec.params = paramRows[0]
			}
			planCtx, pin, err := exec.store.acquireSnapshot(ctx)
			if err != nil {
				return execResult{}, err
			}
			cols, _, err := exec.resultColumns(planCtx, ps.Stmt, paramTypes)
			pin.release()
			if err != nil {
				return execResult{}, err
			}
			// As each execution declares them (declareNumericResult).
			cols, _ = exec.declareNumericColumns(cols)
			combined.isQuery = true
			combined.cols = append([]resultColumn(nil), cols...)
			if so != nil {
				so.cols = cols
			}
		}
		for _, row := range paramRows {
			res, err := exec.execute(ctx, ps, row, paramTypes, so)
			if err != nil {
				return execResult{}, err
			}
			if res.stream != nil {
				return res, nil // the only row
			}
			if res.isQuery {
				cols := res.declaredCols
				if cols == nil {
					cols = res.cols
				}
				if !combined.isQuery {
					combined.isQuery, combined.cols = true, cols
				}
				if exec.store != nil && exec.store.snapshots && !resultSchema(combined.cols).Equal(resultSchema(cols)) {
					return execResult{}, errorf(adbc.StatusInvalidState, "result schema changed between parameter executions")
				}
				combined.rows = append(combined.rows, res.rows...)
			}
			if res.affected >= 0 && combined.affected >= 0 {
				combined.affected += res.affected
			} else {
				combined.affected = -1
			}
		}
		// resultColumns describes unresolved NUMERIC before execution. Each
		// parameter row can resolve a different scale; reconcile the combined
		// schema before Arrow builders consume their unscaled integer values.
		combined, err = exec.fitResult(combined, nil)
		if err != nil {
			return execResult{}, err
		}
		last = combined
	}
	return last, nil
}

func (s *statementImpl) ExecuteQuery(ctx context.Context) (reader array.RecordReader, count int64, resultErr error) {
	s.undoHandle = ""
	if s.operationAction != "" {
		return nil, -1, errorf(adbc.StatusInvalidState, "operation actions require ExecuteUpdate")
	}
	op := s.startUsage()
	if op != nil {
		ctx = context.WithValue(ctx, usageOperationContextKey{}, op)
	}
	defer func() {
		if op == nil {
			return
		}
		if resultErr != nil {
			op.finish(resultErr, false)
			return
		}
		op.ready()
		switch op.kind {
		case "insert", "update", "delete", "merge", "ddl", "ingest":
			op.affected(count)
		}
		if op.kind == "ingest" {
			op.finish(nil, false)
			return
		}
		reader = &usageReader{RecordReader: reader, op: op, refs: 1}
	}()
	if s.ipc.active() {
		return nil, -1, errorf(adbc.StatusInvalidState, "IPC input/output requires ExecuteUpdate (ExecuteQuery with a NULL output stream in C)")
	}
	return s.executeQuery(ctx)
}

func (s *statementImpl) executeQuery(ctx context.Context) (array.RecordReader, int64, error) {
	s.scanMetrics = nil
	if err := s.checkExecution(); err != nil {
		return nil, -1, err
	}
	if s.scanWithArrow && (s.arrowSearch != nil || s.substrait != nil || s.ingest.TableName != "" || s.conn.flex && !s.conn.directArrowBackend() || s.executionBackend == "cuda") {
		return nil, -1, errorf(adbc.StatusNotImplemented, "Arrow scan transport requires managed SQL on a compatible Redis database")
	}
	if s.scanWithArrow && (!s.conn.arrowSearchSingleEndpoint() || s.conn.store.hasSharedReadView()) {
		return nil, -1, errorf(adbc.StatusNotImplemented, "Arrow scan transport requires a single Redis database endpoint without a shared read view")
	}

	if s.arrowSearch != nil {
		reader, count, err := s.executeArrowSearch(ctx)
		if err != nil {
			return nil, -1, err
		}
		reader, err = s.resultLayouts.wrap(ctx, s.conn.Alloc, reader)
		return reader, count, err
	}
	if s.substrait != nil {
		return s.subQuery(ctx)
	}
	if s.executionBackend == "cuda" && s.ingest.TableName != "" {
		return nil, -1, errorf(adbc.StatusNotImplemented, "CUDA ingestion uses BindDevice with execution_backend=cpu")
	}
	if s.ingest.TableName != "" {
		n, err := s.executeIngest(ctx)
		if err != nil {
			return nil, n, err
		}
		rdr, err := recordsReader(s.conn.Alloc, nil, nil)
		return rdr, n, err
	}
	res, err := s.run(ctx, s.executionBackend != "cuda")
	if err != nil {
		return nil, -1, err
	}
	if res.stream != nil {
		rdr, err := s.resultLayouts.wrap(ctx, s.conn.Alloc, res.stream)
		return rdr, res.affected, err
	}
	if !res.isQuery {
		rdr, err := recordsReader(s.conn.Alloc, nil, nil)
		return rdr, res.affected, err
	}
	rdr, err := recordsReader(s.conn.Alloc, res.cols, res.rows)
	if err != nil {
		return nil, -1, invalidArg(err)
	}
	rdr, err = s.resultLayouts.wrap(ctx, s.conn.Alloc, rdr)
	return rdr, int64(len(res.rows)), err
}

func (s *statementImpl) ExecuteUpdate(ctx context.Context) (count int64, resultErr error) {
	s.undoHandle = ""
	if s.scanWithArrow {
		return -1, errorf(adbc.StatusNotImplemented, "Arrow scan transport requires ExecuteQuery")
	}
	op := s.startUsage()
	if op != nil {
		ctx = context.WithValue(ctx, usageOperationContextKey{}, op)
	}
	defer func() {
		if op != nil {
			op.affected(count)
			op.finish(resultErr, false)
		}
	}()
	if err := s.checkExecution(); err != nil {
		return -1, err
	}
	if s.arrowSearch != nil {
		return -1, errorf(adbc.StatusInvalidState, "ARROW.SEARCH requires ExecuteQuery")
	}
	if s.operationAction != "" && s.operationAction != "prepare" && s.operationAction != "commit_with_undo" {
		return s.executeOperationAction(ctx)
	}
	if s.operationAction == "prepare" || s.operationAction == "commit_with_undo" {
		undo := s.operationAction == "commit_with_undo"
		if undo && !s.conn.store.snapshots {
			return -1, snapshotUndoUnsupported()
		}
		if s.substrait != nil || s.ipc.active() {
			return -1, errorf(adbc.StatusNotImplemented, "operation preparation requires SQL or bound Arrow ingestion")
		}
		s.operationHandle = ""
		request := &snapshotOperationRequest{Retention: s.operationRetention, Undo: undo}
		ctx = context.WithValue(ctx, snapshotOperationRequestKey{}, request)
		defer func() { s.operationHandle = request.Handle; resultErr = operationError(request.Handle, resultErr) }()
	}
	if s.substrait != nil {
		r, _, err := s.subQuery(ctx)
		if err != nil {
			return -1, err
		}
		defer r.Release()
		for r.Next() {
		}
		return -1, r.Err()
	}
	if s.executionBackend == "cuda" {
		return -1, errorf(adbc.StatusNotImplemented, "CUDA requires ExecuteQuery; updates and ingestion use execution_backend=cpu")
	}
	if s.ipc.active() {
		return s.executeIPC(ctx)
	}
	if s.ingest.TableName != "" {
		return s.executeIngest(ctx)
	}
	res, err := s.run(ctx, false)
	if err != nil {
		return -1, err
	}
	return res.affected, nil
}

func (s *statementImpl) ExecuteSchema(ctx context.Context) (*arrow.Schema, error) {
	if err := s.checkExecution(); err != nil {
		return nil, err
	}
	if s.arrowSearch != nil {
		e, ps, err := s.arrowSearchSelect()
		if err != nil {
			return nil, err
		}
		defer e.planningOnly(true)()
		p, err := e.planSelect(ctx, ps.Stmt.(*SelectStmt), nil)
		if err != nil {
			return nil, err
		}
		return s.resultLayouts.schema(resultSchema(p.columns()))
	}
	if err := s.registerForeignReferences(ctx); err != nil {
		return nil, err
	}
	ctx, pin, snapshotErr := s.conn.store.acquireSnapshot(ctx)
	if snapshotErr != nil {
		return nil, snapshotErr
	}
	defer pin.release()
	if s.substrait != nil {
		return s.subSchema(ctx)
	}
	parsed, err := s.parse()
	if err != nil {
		return nil, err
	}
	var paramTypes []ColType
	if err := s.prepareExtensionInput(); err != nil {
		return nil, err
	}
	if s.params != nil {
		for _, f := range s.params.Schema().Fields() {
			t, err := colTypeFromField(f)
			if err != nil {
				return nil, errorf(adbc.StatusNotImplemented, "parameter %d: %v", len(paramTypes)+1, err)
			}
			if f.Type.ID() == arrow.NULL {
				t = typeNull
			}
			paramTypes = append(paramTypes, t)
		}
	}
	e := s.executor()
	cols, ok, noRows, err := e.resultShape(ctx, parsed[len(parsed)-1].Stmt, paramTypes)
	if err != nil {
		return nil, err
	}
	if !ok {
		return arrow.NewSchema(nil, nil), nil
	}
	// adbc.redis.unconstrained_numeric gives such columns a declared type,
	// as execution does (declareNumericResult, declareNumericRows).
	cols, _ = e.declareNumericColumns(cols)
	// Execution gives such a column the precision and scale of its values
	// (fitResult), and only a result without rows its declared fallback.
	// Report the fallback only when it is what execution returns, so that a
	// caller can plan from the schema: refusing tells it to read the schema
	// from the result stream, or to cast.
	if c, dependent := valueDependentColumn(cols); dependent && !noRows {
		return nil, stateErrorf(stateFeatureNotSupported, "ExecuteSchema can't describe result column %q: an unconstrained NUMERIC takes its Arrow precision and scale from the values it returns; read the schema from the executed result, or CAST the column to NUMERIC(p,s)", c.Name)
	}
	return s.resultLayouts.schema(resultSchema(cols))
}
