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

// Transaction control and session settings.
//
// ADBC defaults to autocommit. ADBC manual transactions and explicit SQL
// blocks can stage managed writes for publication together.
//
//   - BEGIN and START TRANSACTION delimit a connection-local SQL block.
//     COMMIT publishes staged managed writes, ROLLBACK discards them, and
//     SAVEPOINT and ROLLBACK TO can rewind part of the private workspace.
//     RELEASE removes checkpoints while keeping the staged work.
//   - SET [SESSION | LOCAL] name {= | TO} value | DEFAULT, RESET and SHOW
//     work on the parameters in the settings table below; other names are
//     errors (unrecognized configuration parameter "x"). search_path sets
//     the connection's current schema and TimeZone its time zone
//     (timezone.go); the others mean nothing to the driver, or have one
//     value it supports, and are accepted, checked and shown.
//   - SET LOCAL lasts until the transaction ends, as in Postgres: COMMIT or
//     ROLLBACK after a BEGIN, or else the end of the script it is in (a
//     script of several statements is Postgres's implicit transaction). A
//     SET LOCAL on its own, outside BEGIN, is checked and has no effect.
//     SET (SESSION) lasts until the connection closes; ROLLBACK doesn't undo
//     it.

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Advertise the target SQL dialect independently of the Redis server release.
// The supported subset and remaining compatibility gaps are documented separately.
const (
	postgresCompatibilityVersion    = "18.0"
	postgresCompatibilityVersionNum = "180000"
)

// ---- statements ----

type TxnKind int

const (
	TxnBegin TxnKind = iota + 1
	TxnCommit
	TxnRollback
	TxnSavepoint
	TxnRollbackTo
	TxnRelease
	TxnSetModes
	TxnSetDefaults
)

// TransactionStmt is SQL transaction or savepoint control.
type TransactionStmt struct {
	Kind TxnKind
	// Word is the statement's keyword, upper case, for messages.
	Word string
	// Chain is set for COMMIT / ROLLBACK AND CHAIN.
	Chain     bool
	Savepoint string
	Modes     transactionModes
}

func (*TransactionStmt) stmtNode() {}

// SetStmt is SET, SET LOCAL and RESET of a parameter, or RESET ALL.
type SetStmt struct {
	// Name is the parameter, lower case ("" for RESET ALL).
	Name  string
	Local bool
	// Default is set for … TO DEFAULT and RESET; otherwise Values holds the
	// values given.
	Default bool
	Values  []SetValue
	All     bool
}

func (*SetStmt) stmtNode() {}

// SetValue is one value of a SET.
type SetValue struct {
	Text string
	Kind SetValueKind
}

type SetValueKind int

const (
	SetWord   SetValueKind = iota + 1 // an identifier or keyword: ON, UTC, public
	SetQuoted                         // a double-quoted identifier
	SetString                         // a string literal
	SetNumber                         // a number, with its sign
	SetOther                          // anything else Postgres takes (INTERVAL '…'), as written
)

// ShowStmt is SHOW name or SHOW ALL.
type ShowStmt struct {
	Name string // lower case; "" for ALL
	All  bool
}

func (*ShowStmt) stmtNode() {}

// ---- parsing ----

// autocommitOnly is the error for unsupported transaction commands.
func autocommitOnly(what string) error {
	return &sqlError{msg: what + " is not supported (autocommit only)"}
}

// parseTransaction parses block and savepoint control.
func (p *parser) parseTransaction() (Stmt, error) {
	word := strings.ToUpper(p.next().text)
	st := &TransactionStmt{Word: word}
	switch word {
	case "SAVEPOINT", "RELEASE":
		st.Kind = TxnSavepoint
		if word == "RELEASE" {
			st.Kind = TxnRelease
			p.acceptKeyword("SAVEPOINT")
		}
		name, err := p.parseIdent()
		st.Savepoint = name
		return st, err
	case "BEGIN", "START":
		if word == "START" {
			if err := p.expectKeyword("TRANSACTION"); err != nil {
				return nil, err
			}
		} else if !p.acceptKeyword("WORK") {
			p.acceptKeyword("TRANSACTION")
		}
		st.Kind = TxnBegin
		return st, p.parseTransactionModes(&st.Modes)
	case "COMMIT", "END":
		st.Kind = TxnCommit
	default: // ROLLBACK, ABORT
		st.Kind = TxnRollback
	}
	if word == "COMMIT" || word == "ROLLBACK" {
		if p.isKeyword("PREPARED") {
			return nil, autocommitOnly(word + " PREPARED")
		}
	}
	if !p.acceptKeyword("WORK") {
		p.acceptKeyword("TRANSACTION")
	}
	if word == "ROLLBACK" && p.acceptKeyword("TO") {
		p.acceptKeyword("SAVEPOINT")
		st.Kind = TxnRollbackTo
		name, err := p.parseIdent()
		st.Savepoint = name
		return st, err
	}
	if p.acceptKeyword("AND") {
		no := p.acceptKeyword("NO")
		if err := p.expectKeyword("CHAIN"); err != nil {
			return nil, err
		}
		st.Chain = !no
	}
	return st, nil
}

// parseTransactionModes accepts PostgreSQL transaction modes and the
// existing compatibility spellings for deferrability.
func (p *parser) parseTransactionModes(modes *transactionModes) error {
	for n := 0; ; n++ {
		comma := n > 0 && p.acceptOp(",")
		switch {
		case p.acceptKeyword("ISOLATION", "LEVEL"):
			switch {
			case p.acceptKeyword("SERIALIZABLE"):
				modes.isolation = isolationSerializable
			case p.acceptKeyword("REPEATABLE", "READ"):
				modes.isolation = isolationRepeatableRead
			case p.acceptKeyword("READ", "COMMITTED"), p.acceptKeyword("READ", "UNCOMMITTED"):
				// PostgreSQL also uses read committed for READ UNCOMMITTED.
				modes.isolation = isolationReadCommitted
			default:
				return syntaxErr("expected an isolation level near %q", p.peek().text)
			}
		case p.acceptKeyword("READ", "WRITE"):
			modes.access = transactionReadWrite
		case p.acceptKeyword("READ", "ONLY"):
			modes.access = transactionReadOnly
		case p.acceptKeyword("DEFERRABLE"):
			modes.deferrable = 1
		case p.acceptKeyword("NOT", "DEFERRABLE"):
			modes.deferrable = -1
		default:
			if comma {
				return syntaxErr("expected a transaction mode near %q", p.peek().text)
			}
			return nil
		}
	}
}

// parseSettingName parses a parameter name and returns it in lower case.
// A qualified name (Postgres's custom parameters) is kept whole, and is
// unrecognized.
func (p *parser) parseSettingName() (string, error) {
	parts, err := p.parseDottedName()
	if err != nil {
		return "", err
	}
	return strings.ToLower(strings.Join(parts, ".")), nil
}

// parseSet parses SET [SESSION | LOCAL] name {= | TO} {value [, …] |
// DEFAULT}, SET … TIME ZONE {value | LOCAL | DEFAULT}, SET … SCHEMA 'value',
// SET … NAMES ['value' | DEFAULT], SET TRANSACTION modes and SET SESSION
// CHARACTERISTICS AS TRANSACTION modes.
func (p *parser) parseSet() (Stmt, error) {
	if err := p.expectKeyword("SET"); err != nil {
		return nil, err
	}
	if p.acceptKeyword("SESSION", "CHARACTERISTICS") {
		if err := p.expectKeyword("AS", "TRANSACTION"); err != nil {
			return nil, err
		}
		st := &TransactionStmt{Kind: TxnSetDefaults, Word: "SET SESSION CHARACTERISTICS"}
		return st, p.parseTransactionModes(&st.Modes)
	}
	if p.acceptKeyword("TRANSACTION") {
		if p.isKeyword("SNAPSHOT") {
			return nil, autocommitOnly("SET TRANSACTION SNAPSHOT")
		}
		st := &TransactionStmt{Kind: TxnSetModes, Word: "SET TRANSACTION"}
		return st, p.parseTransactionModes(&st.Modes)
	}
	st := &SetStmt{}
	if p.acceptKeyword("LOCAL") {
		st.Local = true
	} else {
		p.acceptKeyword("SESSION")
	}
	switch {
	case p.acceptKeyword("TIME", "ZONE"):
		st.Name = "timezone"
		switch {
		case p.acceptKeyword("LOCAL"), p.acceptKeyword("DEFAULT"):
			st.Default = true
		case p.isKeyword("INTERVAL"):
			// INTERVAL '-08:00' [HOUR TO MINUTE]: an offset, not UTC.
			start := p.peek().pos
			for p.peek().kind != tokEOF && !p.isOp(";") {
				p.pos++
			}
			st.Values = []SetValue{{Text: strings.TrimSpace(p.src[start:p.peek().pos]), Kind: SetOther}}
		default:
			v, err := p.parseSetValue()
			if err != nil {
				return nil, err
			}
			st.Values = []SetValue{v}
		}
		return st, nil
	case p.acceptKeyword("SCHEMA"):
		st.Name = "search_path"
		t := p.peek()
		if t.kind != tokString {
			return nil, syntaxErr("expected a string after SET SCHEMA near %q", t.text)
		}
		p.pos++
		st.Values = []SetValue{{Text: t.text, Kind: SetString}}
		return st, nil
	case p.acceptKeyword("NAMES"):
		st.Name = "client_encoding"
		if p.acceptKeyword("DEFAULT") || p.isOp(";") || p.peek().kind == tokEOF {
			st.Default = true
			return st, nil
		}
		v, err := p.parseSetValue()
		if err != nil {
			return nil, err
		}
		st.Values = []SetValue{v}
		return st, nil
	}
	name, err := p.parseSettingName()
	if err != nil {
		return nil, err
	}
	st.Name = name
	if !p.acceptOp("=") && !p.acceptKeyword("TO") {
		return nil, syntaxErr("expected = or TO after SET %s near %q", name, p.peek().text)
	}
	if p.acceptKeyword("DEFAULT") {
		st.Default = true
		return st, nil
	}
	for {
		v, err := p.parseSetValue()
		if err != nil {
			return nil, err
		}
		st.Values = append(st.Values, v)
		if !p.acceptOp(",") {
			return st, nil
		}
	}
}

// parseSetValue parses one value of a SET: a word (an identifier or a
// keyword such as ON), a quoted identifier, a string or a signed number.
func (p *parser) parseSetValue() (SetValue, error) {
	t := p.peek()
	switch t.kind {
	case tokIdent:
		p.pos++
		return SetValue{Text: t.text, Kind: SetWord}, nil
	case tokQuotedIdent:
		p.pos++
		return SetValue{Text: t.text, Kind: SetQuoted}, nil
	case tokString:
		p.pos++
		return SetValue{Text: t.text, Kind: SetString}, nil
	case tokNumber:
		p.pos++
		return SetValue{Text: t.text, Kind: SetNumber}, nil
	case tokOp:
		if (t.text == "-" || t.text == "+") && p.peekAt(1).kind == tokNumber {
			p.pos += 2
			text := p.toks[p.pos-1].text
			if t.text == "-" {
				text = "-" + text
			}
			return SetValue{Text: text, Kind: SetNumber}, nil
		}
	}
	return SetValue{}, syntaxErr("expected a value near %q", t.text)
}

// parseReset parses RESET name, RESET TIME ZONE and RESET ALL.
func (p *parser) parseReset() (Stmt, error) {
	if err := p.expectKeyword("RESET"); err != nil {
		return nil, err
	}
	switch {
	case p.acceptKeyword("ALL"):
		return &SetStmt{All: true, Default: true}, nil
	case p.acceptKeyword("TIME", "ZONE"):
		return &SetStmt{Name: "timezone", Default: true}, nil
	}
	name, err := p.parseSettingName()
	if err != nil {
		return nil, err
	}
	return &SetStmt{Name: name, Default: true}, nil
}

// parseShow parses SHOW name, SHOW TIME ZONE and SHOW ALL.
func (p *parser) parseShow() (Stmt, error) {
	if err := p.expectKeyword("SHOW"); err != nil {
		return nil, err
	}
	switch {
	case p.acceptKeyword("ALL"):
		return &ShowStmt{All: true}, nil
	case p.acceptKeyword("TIME", "ZONE"):
		return &ShowStmt{Name: "timezone"}, nil
	case p.acceptKeyword("TRANSACTION", "ISOLATION", "LEVEL"):
		return &ShowStmt{Name: "transaction_isolation"}, nil
	}
	name, err := p.parseSettingName()
	if err != nil {
		return nil, err
	}
	return &ShowStmt{Name: name}, nil
}

// ---- the session ----

// paramValue is a parameter's value: its text, as SHOW shows it, for
// search_path the schema it selects, and for TimeZone the zone.
type paramValue struct {
	timeout time.Duration
	text    string
	schema  string
	zone    tzZone
}

// utcParam is TimeZone's value UTC.
var utcParam = paramValue{text: "UTC", zone: utcZone}

// timeZoneParam checks a value of TimeZone (also adbc.redis.time_zone).
func timeZoneParam(text string) (paramValue, error) {
	z, shown, err := sessionZone(text)
	return paramValue{text: shown, zone: z}, err
}

// session is a connection's settings.
type session struct {
	defaultStatementTimeout *time.Duration
	catalogID               string
	catalog                 string // logical current catalog; empty preserves the default redis catalog
	random                  sqlRandom
	sequenceBlocks          map[string]sequenceBlock
	lastSequenceName        TableName
	sequenceValues          map[string]int64
	lastSequence            string
	lastUndoHandle          atomic.Pointer[string]
	// defaultSchema is adbc.redis.default_schema, which RESET search_path
	// goes back to; defaultZone adbc.redis.time_zone (UTC unless set), which
	// RESET timezone goes back to.
	defaultSchema string
	defaultZone   paramValue
	// vals are the values set for the session (by SET, or the current
	// schema by SetCurrentDbSchema); local those set by SET LOCAL, until
	// the transaction ends. Both by lower-case name.
	vals            map[string]paramValue
	local           map[string]paramValue
	inBlock         atomic.Bool
	adbcManual      atomic.Bool
	blockMu         sync.Mutex
	blockBusy       bool
	blockFailed     bool
	blockClosed     bool
	blockWorkspace  *sqlBlockWorkspace
	blockSavepoints []sqlBlockSavepoint
	blockModes      transactionModes
	defaultModes    transactionModes
	blockStarted    bool
	// user is the Redis ACL username exposed through Postgres-compatible
	// session-user functions and keywords.
	user string
}

func newSession(schema string) *session {
	return &session{defaultSchema: schema, defaultZone: utcParam, vals: map[string]paramValue{}, user: "default"}
}

func (s *session) adbcTransactionActive() bool {
	return s != nil && s.adbcManual.Load()
}

// zone is the session time zone.
func (s *session) zone() tzZone { return s.value("timezone").zone }

// zone is the session time zone of the statement being run (UTC for an
// executor without a connection).
func (e *executor) zone() tzZone {
	var z tzZone
	switch {
	case e == nil || e.sess == nil:
		return utcZone
	case e.tzKnown:
		z = e.tz
	default:
		z = e.sess.zone()
	}
	if !e.now.IsZero() {
		// A time with time zone takes the zone's offset at the statement's
		// time, as Postgres takes it at the transaction's.
		z.now, z.hasNow = e.now.Unix(), true
	}
	return z
}

// readZone reads the session time zone for zone, when a statement starts
// and after one that may change it.
func (e *executor) readZone() {
	e.tzKnown = false
	if e.sess != nil {
		e.tz, e.tzKnown = e.sess.zone(), true
	}
}

// zone is the session time zone expressions are evaluated in.
func (env *evalEnv) zone() tzZone {
	if env == nil {
		return utcZone
	}
	return env.exec.zone()
}

// setDefaultZone makes v the session's default time zone and its current
// one (adbc.redis.time_zone on the connection).
func (s *session) setDefaultZone(v paramValue) {
	s.defaultZone = v
	delete(s.vals, "timezone")
	delete(s.local, "timezone")
}

// value returns a parameter's current value.
func (s *session) value(name string) paramValue {
	if v, ok := s.local[name]; ok {
		return v
	}
	if v, ok := s.vals[name]; ok {
		return v
	}
	def, _ := lookupSessionSetting(name)
	return def.initial(s)
}

// currentSchema is the schema unqualified names use.
func (s *session) currentSchema() string { return s.value("search_path").schema }

// setSchema makes schema the current schema for the session (the ADBC
// current schema).
func (s *session) setSchema(schema string) {
	s.vals["search_path"] = paramValue{text: quoteSchemaName(schema), schema: schema}
	delete(s.local, "search_path")
}

// endTransaction drops what SET LOCAL set.
func (s *session) endTransaction() { s.local = nil }

// endScript runs when a script has run: outside BEGIN, the script was the
// transaction.
func (s *session) endScript() {
	if !s.inBlock.Load() {
		s.endTransaction()
	}
}

// ---- running the statements ----

func (e *executor) runTransaction(ctx context.Context, st *TransactionStmt) (string, error) {
	if snapshotOf(ctx) != nil {
		return "", stateErrorf(stateFeatureNotSupported, "transaction control requires a top-level statement")
	}
	if st.Kind == TxnSavepoint || st.Kind == TxnRollbackTo || st.Kind == TxnRelease {
		return "", e.runSQLSavepoint(ctx, st)
	}
	s := e.sess
	s.blockMu.Lock()
	if s.blockBusy || s.blockClosed {
		s.blockMu.Unlock()
		return "", errorf(adbc.StatusInvalidState, "the SQL block is busy or closed")
	}
	switch st.Kind {
	case TxnBegin, TxnSetModes, TxnSetDefaults:
		defer s.blockMu.Unlock()
		return "", e.configureSQLTransaction(st)
	}
	if st.Chain && !s.inBlock.Load() {
		s.blockMu.Unlock()
		return "", errorf(adbc.StatusInvalidState, "%s AND CHAIN can only be used in transaction blocks", st.Word)
	}
	handle, err := s.finishBlock(ctx, st.Kind, st.Chain, false)
	e.schema = catalogSchema(s.currentCatalog(), s.currentSchema())
	return handle, err
}

// finishBlock takes ownership of the current workspace and unlocks blockMu.
func (s *session) finishBlock(ctx context.Context, kind TxnKind, chain, enableAutocommit bool) (string, error) {
	w, failed, checkpoints := s.blockWorkspace, s.blockFailed, s.blockSavepoints
	s.blockBusy = true
	s.blockWorkspace = nil
	s.blockSavepoints = nil
	s.blockMu.Unlock()
	defer discardSQLSavepoints(checkpoints, w, nil)
	var handle string
	var err error
	if kind == TxnCommit && !failed {
		handle, err = w.commit(ctx, s)
	} else {
		w.discard()
		if kind == TxnCommit {
			err = errorf(adbc.StatusInvalidState, "the SQL block failed and was discarded")
		}
	}
	s.blockMu.Lock()
	s.blockFailed = false
	s.blockBusy = false
	s.blockStarted = false
	s.endTransaction()
	if !chain || err != nil {
		s.blockModes = s.defaultModes
	}
	if enableAutocommit && err == nil {
		s.adbcManual.Store(false)
	}
	s.inBlock.Store(!s.blockClosed && (s.adbcManual.Load() || chain && err == nil))
	s.blockMu.Unlock()
	return handle, err
}

func unrecognizedParam(name string) error {
	return errorf(adbc.StatusInvalidArgument, "unrecognized configuration parameter %q", name)
}

func (e *executor) runSet(st *SetStmt) error {
	s := e.sess
	if st.All {
		s.vals, s.local = map[string]paramValue{}, nil
		e.schema = catalogSchema(s.currentCatalog(), s.currentSchema())
		return nil
	}
	def, ok := lookupSessionSetting(st.Name)
	if !ok {
		return unrecognizedParam(st.Name)
	}
	if def.parse == nil {
		return errorf(adbc.StatusInvalidArgument, "parameter %q cannot be changed", st.Name)
	}
	var v paramValue
	if st.Default {
		v = def.initial(s)
	} else {
		var err error
		if v, err = def.parse(st.Values, s.value(st.Name)); err != nil {
			return err
		}
	}
	switch {
	case st.Local && !s.inBlock.Load() && !e.script:
		// Outside a transaction, SET LOCAL has no effect (Postgres warns).
	case st.Local:
		if s.local == nil {
			s.local = map[string]paramValue{}
		}
		s.local[st.Name] = v
	default:
		s.vals[st.Name] = v
		delete(s.local, st.Name)
	}
	e.schema = catalogSchema(s.currentCatalog(), s.currentSchema())
	return nil
}

// showColumns are the result columns of a SHOW.
func showColumns(st *ShowStmt) ([]resultColumn, error) {
	if st.All {
		return []resultColumn{{Name: "name", Type: typeString}, {Name: "setting", Type: typeString}, {Name: "description", Type: typeString}}, nil
	}
	def, ok := lookupSessionSetting(st.Name)
	if !ok {
		return nil, unrecognizedParam(st.Name)
	}
	return []resultColumn{{Name: def.name, Type: typeString}}, nil
}

func (e *executor) runShow(st *ShowStmt) (execResult, error) {
	cols, err := showColumns(st)
	if err != nil {
		return execResult{}, err
	}
	var rows [][]Value
	if st.All {
		names := make([]string, 0, len(settings))
		for n := range settings {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			def := settings[n]
			rows = append(rows, []Value{stringValue(def.name), stringValue(e.sess.value(n).text), stringValue(def.desc)})
		}
	} else {
		rows = [][]Value{{stringValue(e.sess.value(st.Name).text)}}
	}
	return execResult{isQuery: true, cols: cols, rows: rows, affected: int64(len(rows))}, nil
}

// ---- the parameters ----

// setting is a parameter SET, RESET and SHOW accept.
type setting struct {
	name string // as Postgres spells it: SHOW's column name
	desc string // SHOW ALL's description
	// initial is the value before any SET; parse checks the values of a
	// SET and returns the new value (cur is the current one).
	initial func(s *session) paramValue
	parse   func(vals []SetValue, cur paramValue) (paramValue, error)
}

func lookupSessionSetting(name string) (*setting, bool) {
	if name == sqlUndoHandleSetting {
		return &lastUndoHandleSetting, true
	}
	def, ok := settings[name]
	return def, ok
}

func fixed(text string) func(*session) paramValue {
	return func(*session) paramValue { return paramValue{text: text} }
}

// settings are the parameters, by lower-case name.
var settings = map[string]*setting{
	"server_version": {
		name: "server_version", desc: "PostgreSQL compatibility version reported by the Redis ADBC driver.", initial: fixed(postgresCompatibilityVersion),
	},
	"server_version_num": {
		name: "server_version_num", desc: "PostgreSQL compatibility version as an integer.", initial: fixed(postgresCompatibilityVersionNum),
	},
	"transaction_isolation": {
		name: "transaction_isolation", desc: "Current transaction isolation level.", initial: func(s *session) paramValue {
			return paramValue{text: s.visibleTransactionModes(false).isolationName()}
		},
	},
	"default_transaction_isolation": {
		name: "default_transaction_isolation", desc: "Isolation level for new transactions.", initial: func(s *session) paramValue {
			return paramValue{text: s.visibleTransactionModes(true).isolationName()}
		},
	},
	"transaction_read_only": {
		name: "transaction_read_only", desc: "Whether the current transaction is read-only.", initial: func(s *session) paramValue {
			return transactionReadOnlySetting(s.visibleTransactionModes(false))
		},
	},
	"default_transaction_read_only": {
		name: "default_transaction_read_only", desc: "Whether new transactions are read-only.", initial: func(s *session) paramValue {
			return transactionReadOnlySetting(s.visibleTransactionModes(true))
		},
	},
	"max_identifier_length": {
		name: "max_identifier_length", desc: "Maximum identifier length in bytes.", initial: fixed("63"),
	},
	"server_encoding": {
		name: "server_encoding", desc: "Server character set encoding.", initial: fixed("UTF8"),
	},
	"integer_datetimes": {
		name: "integer_datetimes", desc: "Date and time values use integer storage.", initial: fixed("on"),
	},
	"is_superuser": {
		name: "is_superuser", desc: "Redis ACL compatibility value.", initial: fixed("off"),
	},
	"search_path": {
		name: "search_path",
		desc: "Sets the schema for unqualified names: the first schema of the list, " +
			`skipping "$user", pg_catalog and pg_temp (adbc.redis.default_schema by default).`,
		initial: func(s *session) paramValue {
			return paramValue{text: quoteSchemaName(s.defaultSchema), schema: s.defaultSchema}
		},
		parse: parseSearchPath,
	},
	"timezone": {
		name: "TimeZone",
		desc: "Time zone for displaying and interpreting time stamps (adbc.redis.time_zone, UTC by default).",
		initial: func(s *session) paramValue {
			return s.defaultZone
		},
		// parse is set by init: an INTERVAL value is evaluated, which
		// refers back to settings.
	},
	"client_encoding": {
		name:    "client_encoding",
		desc:    "Client's character set encoding. Only UTF8 is supported.",
		initial: fixed("UTF8"),
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue("client_encoding", vals)
			if err != nil {
				return paramValue{}, err
			}
			switch strings.ToUpper(v.Text) {
			case "UTF8", "UTF-8", "UNICODE":
				return paramValue{text: "UTF8"}, nil
			}
			return paramValue{}, onlyValue("client_encoding", v.Text, "UTF8")
		},
	},
	"application_name": {
		name:    "application_name",
		desc:    "Name of the application. Accepted and shown; the driver doesn't use it.",
		initial: fixed(""),
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue("application_name", vals)
			return paramValue{text: v.Text}, err
		},
	},
	"standard_conforming_strings": {
		name:    "standard_conforming_strings",
		desc:    "'...' strings treat backslashes literally. Only on is supported.",
		initial: fixed("on"),
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue("standard_conforming_strings", vals)
			if err != nil {
				return paramValue{}, err
			}
			b, ok := parseBoolSetting(v.Text)
			if !ok {
				return paramValue{}, errorf(adbc.StatusInvalidArgument, "parameter %q requires a Boolean value", "standard_conforming_strings")
			}
			if !b {
				return paramValue{}, onlyValue("standard_conforming_strings", v.Text, "on")
			}
			return paramValue{text: "on"}, nil
		},
	},
	"statement_timeout":                   timeoutSetting("statement_timeout", "Maximum allowed duration of a SQL statement or Arrow ingestion."),
	"lock_timeout":                        timeoutSetting("lock_timeout", "Maximum allowed duration of any wait for a lock. Accepted and shown; the driver takes no locks."),
	"idle_in_transaction_session_timeout": timeoutSetting("idle_in_transaction_session_timeout", "Maximum allowed idle time in a transaction. Accepted and shown; there are no transactions."),
	"extra_float_digits": {
		name:    "extra_float_digits",
		desc:    "Extra digits for floating-point values shown as text. Accepted and shown; results are Arrow values.",
		initial: fixed("1"),
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue("extra_float_digits", vals)
			if err != nil {
				return paramValue{}, err
			}
			n, err := strconv.Atoi(strings.TrimSpace(v.Text))
			if err != nil {
				return paramValue{}, invalidValue("extra_float_digits", v.Text)
			}
			if n < -15 || n > 3 {
				return paramValue{}, errorf(adbc.StatusInvalidArgument, `%d is outside the valid range for parameter "extra_float_digits" (-15 .. 3)`, n)
			}
			return paramValue{text: strconv.Itoa(n)}, nil
		},
	},
	"datestyle": {
		name:    "DateStyle",
		desc:    "Display format for date and time values. Only ISO is supported; the order (MDY, DMY, YMD) has no effect, as only ISO dates are read.",
		initial: fixed("ISO, MDY"),
		parse:   parseDateStyle,
	},
	"intervalstyle": {
		name:    "IntervalStyle",
		desc:    "Display format for interval values. Only postgres is supported.",
		initial: fixed("postgres"),
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue("IntervalStyle", vals)
			if err != nil {
				return paramValue{}, err
			}
			switch strings.ToLower(v.Text) {
			case "postgres":
				return paramValue{text: "postgres"}, nil
			case "postgres_verbose", "sql_standard", "iso_8601":
				return paramValue{}, onlyValue("IntervalStyle", v.Text, "postgres")
			}
			return paramValue{}, invalidValue("IntervalStyle", v.Text)
		},
	},
}

func init() {
	settings["timezone"].parse = func(vals []SetValue, _ paramValue) (paramValue, error) {
		v, err := oneValue("TimeZone", vals)
		if err != nil {
			return paramValue{}, err
		}
		return timeZoneParam(v.Text)
	}
}

func invalidValue(name, text string) error {
	return errorf(adbc.StatusInvalidArgument, "invalid value for parameter %q: %q", name, text)
}

// onlyValue is the error for a value Postgres accepts that the driver
// doesn't.
func onlyValue(name, text, only string) error {
	return errorf(adbc.StatusNotImplemented, "invalid value for parameter %q: %q (only %s is supported)", name, text, only)
}

// oneValue returns the value of a parameter that takes one.
func oneValue(name string, vals []SetValue) (SetValue, error) {
	if len(vals) != 1 {
		return SetValue{}, errorf(adbc.StatusInvalidArgument, "SET %s takes only one argument", name)
	}
	return vals[0], nil
}

// parseBoolSetting parses a Boolean value as Postgres does.
func parseBoolSetting(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "true", "yes", "1", "t", "y":
		return true, true
	case "off", "false", "no", "0", "f", "n", "of":
		return false, true
	}
	return false, false
}

// timeoutSetting is a parameter in milliseconds, as Postgres's timeouts.
func timeoutSetting(name, desc string) *setting {
	return &setting{
		name: name,
		desc: desc,
		initial: func(s *session) paramValue {
			if name == "statement_timeout" {
				d := statementTimeoutDefault(s.defaultStatementTimeout)
				text := formatMillis(d.Milliseconds())
				if d%time.Millisecond != 0 {
					text = strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', -1, 64) + "ms"
				}
				return paramValue{text: text, timeout: d}
			}
			return paramValue{text: "0"}
		},
		parse: func(vals []SetValue, _ paramValue) (paramValue, error) {
			v, err := oneValue(name, vals)
			if err != nil {
				return paramValue{}, err
			}
			ms, ok := parseMillis(v.Text)
			if !ok {
				return paramValue{}, errorf(adbc.StatusInvalidArgument,
					`invalid value for parameter %q: %q (valid units are "us", "ms", "s", "min", "h" and "d")`, name, v.Text)
			}
			if ms < 0 || ms > math.MaxInt32 {
				return paramValue{}, errorf(adbc.StatusInvalidArgument,
					"%.0f ms is outside the valid range for parameter %q (0 .. %d)", ms, name, math.MaxInt32)
			}
			return paramValue{text: formatMillis(int64(ms)), timeout: time.Duration(ms) * time.Millisecond}, nil
		},
	}
}

var millisUnits = map[string]float64{"us": 0.001, "ms": 1, "s": 1000, "min": 60_000, "h": 3_600_000, "d": 86_400_000}

// parseMillis parses a number of milliseconds, or a number with a unit (5s,
// 1.5 min), rounded to the millisecond as Postgres does.
func parseMillis(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.' || s[i] == '-' || s[i] == '+') {
		i++
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, false
	}
	factor := 1.0
	if unit := strings.TrimSpace(s[i:]); unit != "" {
		f, ok := millisUnits[unit]
		if !ok {
			return 0, false
		}
		factor = f
	}
	return math.Round(n * factor), true
}

// formatMillis shows milliseconds in the largest unit that holds them
// exactly, as Postgres does: 5000 is 5s, 1500 is 1500ms.
func formatMillis(ms int64) string {
	if ms == 0 {
		return "0"
	}
	for _, u := range []struct {
		name string
		ms   int64
	}{{"d", 86_400_000}, {"h", 3_600_000}, {"min", 60_000}, {"s", 1000}} {
		if ms%u.ms == 0 {
			return fmt.Sprintf("%d%s", ms/u.ms, u.name)
		}
	}
	return fmt.Sprintf("%dms", ms)
}

// parseDateStyle parses DateStyle: an output style (only ISO) and an order
// for reading ambiguous dates, in any order, in one or several values.
func parseDateStyle(vals []SetValue, cur paramValue) (paramValue, error) {
	order := "MDY"
	if _, o, ok := strings.Cut(cur.text, ", "); ok {
		order = o
	}
	for _, v := range vals {
		for _, part := range strings.FieldsFunc(v.Text, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			switch strings.ToUpper(part) {
			case "ISO":
			case "SQL", "POSTGRES", "GERMAN":
				return paramValue{}, onlyValue("DateStyle", v.Text, "ISO")
			case "MDY", "US", "NONEURO", "NONEUROPEAN":
				order = "MDY"
			case "DMY", "EURO", "EUROPEAN":
				order = "DMY"
			case "YMD":
				order = "YMD"
			default:
				return paramValue{}, invalidValue("DateStyle", v.Text)
			}
		}
	}
	return paramValue{text: "ISO, " + order}, nil
}

// parseSearchPath parses search_path. Unqualified names use its first
// schema, skipping "$user" (Postgres's default list starts with it, and it
// rarely names a schema), pg_catalog (whose objects the driver doesn't have
// as tables) and pg_temp (temporary objects are always found first). A
// schema isn't checked to exist, as for adbc.redis.default_schema.
func parseSearchPath(vals []SetValue, _ paramValue) (paramValue, error) {
	names := make([]string, len(vals))
	schema := ""
	for i, v := range vals {
		if err := validateLogicalSchema(v.Text); err != nil {
			return paramValue{}, err
		}
		if v.Kind == SetNumber {
			return paramValue{}, invalidValue("search_path", v.Text)
		}
		names[i] = quoteSchemaName(v.Text)
		switch {
		case schema != "", v.Text == "$user", strings.EqualFold(v.Text, "pg_catalog"), isTempAlias(v.Text), v.Text == "":
		case isTempSchema(v.Text):
			return paramValue{}, errorf(adbc.StatusInvalidArgument, "schema name %q is reserved for temporary tables and views", v.Text)
		default:
			schema = v.Text
		}
	}
	text := strings.Join(names, ", ")
	if schema == "" {
		return paramValue{}, errorf(adbc.StatusInvalidArgument,
			`search_path names no schema to use (%s; "$user", pg_catalog and pg_temp are skipped)`, text)
	}
	return paramValue{text: text, schema: schema}, nil
}

// quoteSchemaName writes a schema name as SHOW search_path shows it: as it
// is if it is a lower-case identifier, otherwise double-quoted.
func quoteSchemaName(name string) string {
	plain := name != "" && !(name[0] >= '0' && name[0] <= '9')
	for _, r := range name {
		plain = plain && (r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}
	if plain {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
