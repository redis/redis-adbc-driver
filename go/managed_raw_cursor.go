// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// managedRawReply is selected before issuing a command. Requests without a
// managed descriptor and nonidentity list aliases retain their existing decoder;
// a consumed raw response can never be retried through that decoder.
func (r *aggRequest) managedRawReply() bool {
	if r.meta == nil || r.meta.Unmanaged || r.meta.Live {
		return false
	}
	for field, alias := range r.listLengths {
		if field != alias {
			return false
		}
	}
	return true
}

// parseManagedRawCursor copies directly from an owned RESP frame into the final
// raw rows. No values borrow frame storage. The common path decodes once; a
// semantic error rescans local framing to recover the cursor for bounded cleanup.
func parseManagedRawCursor(raw []byte, lists map[string]string) ([]aggRow, int64, bool, error) {
	return parseManagedRawCursorWith(raw, func(r *managedRESP) ([]aggRow, bool, error) { return readManagedResults(r, lists) })
}

func (c *aggCursor) parseRawFrame(ctx context.Context, raw []byte) ([]aggRow, int64, bool, error) {
	phase := addressDiscoveryPhases(ctx)
	if phase == nil {
		return parseManagedRawCursor(raw, c.listLengths)
	}
	start := time.Now()
	rows, cursor, warning, err := parseManagedRawCursor(raw, c.listLengths)
	phase.parseNanos.Add(time.Since(start).Nanoseconds())
	phase.parseCalls.Add(1)
	phase.parseRows.Add(int64(len(rows)))
	return rows, cursor, warning, err
}

func parseManagedRawCursorWith[T any](raw []byte, read func(*managedRESP) ([]T, bool, error)) (rows []T, cursor int64, warning bool, err error) {
	defer func() {
		if err != nil {
			rows = nil
			err = errorf(adbc.StatusInternal, "invalid managed aggregate cursor reply: %v", err)
		}
	}()
	r := managedRESP{keyRESP: keyRESP{data: raw}}
	n, err := r.count('*')
	if err != nil {
		return nil, 0, false, err
	}
	if n != 2 {
		return nil, 0, false, fmt.Errorf("expected cursor pair")
	}
	start := r.at
	rows, warning, err = read(&r)
	if err != nil {
		// Recovery only inspects the already-owned frame; never repeat a command.
		// A malformed semantic row may still have a structurally valid cursor ID.
		recovery := managedRESP{keyRESP: keyRESP{data: raw, at: start}}
		if recovery.skip(0) == nil {
			cursor, _ = readManagedCursorID(&recovery)
		}
		return nil, cursor, warning, err
	}
	cursor, err = readManagedCursorID(&r)
	if err == nil && r.at != len(raw) {
		err = fmt.Errorf("trailing cursor data")
	}
	return rows, cursor, warning, err
}

func readManagedCursorID(r *managedRESP) (int64, error) {
	start := r.at
	kind, line, err := r.line()
	if err != nil {
		return 0, err
	}
	var cursor int64
	if kind == ':' {
		cursor, err = strconv.ParseInt(string(line), 10, 64)
	} else if kind == '$' || kind == '+' {
		r.at = start
		var text string
		text, err = r.text()
		if err == nil {
			cursor, err = strconv.ParseInt(text, 10, 64)
		}
	} else {
		err = fmt.Errorf("invalid cursor id type")
	}
	if err != nil || cursor < 0 {
		return 0, fmt.Errorf("invalid cursor id")
	}
	return cursor, nil
}

func readManagedResults(r *managedRESP, lists map[string]string) ([]aggRow, bool, error) {
	return readManagedResultsWith(r, func(r *managedRESP) (aggRow, error) { return readManagedRow(r, lists) })
}

func readManagedResultsWith[T any](r *managedRESP, readRow func(*managedRESP) (T, error)) ([]T, bool, error) {
	if err := r.attributes(0); err != nil {
		return nil, false, err
	}
	if r.at >= len(r.data) {
		return nil, false, fmt.Errorf("missing aggregate results")
	}
	if r.data[r.at] == '*' {
		n, err := r.count('*')
		if err != nil {
			return nil, false, err
		}
		if n == 0 {
			return nil, false, nil
		}
		if err = r.skip(0); err != nil {
			return nil, false, err
		}
		rows := make([]T, 0, n-1)
		for i := 1; i < n; i++ {
			row, err := readRow(r)
			if err != nil {
				return nil, false, err
			}
			rows = append(rows, row)
		}
		return rows, false, nil
	}
	n, err := r.count('%')
	if err != nil {
		return nil, false, err
	}
	var rows []T
	found, w1, w2 := false, false, false
	for range n {
		name, err := r.text()
		if err != nil {
			return nil, false, err
		}
		switch name {
		case "results":
			count, err := r.count('*')
			if err != nil {
				return nil, false, err
			}
			rows = make([]T, 0, count)
			found = true
			for range count {
				row, err := readRow(r)
				if err != nil {
					return nil, false, err
				}
				rows = append(rows, row)
			}
		case "warning", "warnings":
			w, err := r.warning(0)
			if err != nil {
				return nil, false, err
			}
			if name == "warning" {
				w1 = w
			} else {
				w2 = w
			}
		default:
			if err := r.skip(0); err != nil {
				return nil, false, err
			}
		}
	}
	if !found {
		return nil, false, fmt.Errorf("missing aggregate results")
	}
	return rows, w1 || w2, nil
}

func readManagedRow(r *managedRESP, lists map[string]string) (aggRow, error) {
	return readManagedRowWith(r, func(r *managedRESP, pairs bool) (aggRow, error) { return readManagedFields(r, lists, pairs) })
}

func readManagedRowWith[T any](r *managedRESP, fields func(*managedRESP, bool) (T, error)) (T, error) {
	var zero T
	if err := r.attributes(0); err != nil {
		return zero, err
	}
	if r.at >= len(r.data) {
		return zero, fmt.Errorf("missing aggregate row")
	}
	if r.data[r.at] == '*' {
		return fields(r, true)
	}
	n, err := r.count('%')
	if err != nil {
		return zero, err
	}
	var row T
	found := false
	for range n {
		name, err := r.text()
		if err != nil {
			return zero, err
		}
		if name == "extra_attributes" {
			row, err = fields(r, false)
			found = true
			if err != nil {
				return zero, err
			}
		} else if err := r.skip(0); err != nil {
			return zero, err
		}
	}
	if !found {
		return zero, fmt.Errorf("missing aggregate attributes")
	}
	return row, nil
}

func readManagedFields(r *managedRESP, lists map[string]string, pairs bool) (aggRow, error) {
	kind := byte('%')
	if pairs {
		kind = '*'
	}
	n, err := r.count(kind)
	if err != nil {
		return nil, err
	}
	if pairs && n%2 != 0 {
		return nil, fmt.Errorf("odd aggregate field list")
	}
	if pairs {
		n /= 2
	}
	row := make(aggRow, n)
	for range n {
		key, err := r.text()
		if err != nil {
			return nil, err
		}
		if err := readManagedField(r, row, key, lists); err != nil {
			return nil, err
		}
	}
	return row, nil
}

func readManagedField(r *managedRESP, row aggRow, key string, lists map[string]string) error {
	if r.at >= len(r.data) {
		return fmt.Errorf("missing aggregate field")
	}
	start := r.at
	kind, line, err := r.line()
	if err != nil {
		return err
	}
	switch kind {
	case '+':
		row[key] = string(line)
	case '$', '=':
		if kind == '$' && string(line) == "-1" {
			delete(row, key)
			return nil
		}
		n, e := strconv.Atoi(string(line))
		if e != nil || n < 0 || n > len(r.data)-r.at-2 {
			return fmt.Errorf("invalid aggregate string length")
		}
		if r.data[r.at+n] != '\r' || r.data[r.at+n+1] != '\n' {
			return fmt.Errorf("invalid aggregate string terminator")
		}
		value := string(r.data[r.at : r.at+n])
		r.at += n + 2
		if kind == '=' {
			if len(value) < 4 || value[3] != ':' {
				return fmt.Errorf("invalid verbatim string")
			}
			value = value[4:]
		}
		row[key] = value
	case ':':
		value, e := strconv.ParseInt(string(line), 10, 64)
		if e != nil {
			return e
		}
		row[key] = strconv.FormatInt(value, 10)
	case ',':
		text := string(line)
		if text == "-nan" {
			text = "NaN"
		}
		value, e := strconv.ParseFloat(text, 64)
		if e != nil {
			return e
		}
		row[key] = strconv.FormatFloat(value, 'g', -1, 64)
	case '*', '~', '>':
		if string(line) == "-1" {
			delete(row, key)
			return nil
		}
		r.at = start
		if alias, ok := lists[key]; ok && alias == key {
			count, e := r.count(kind)
			if e != nil {
				return e
			}
			for range count {
				if e := r.skip(0); e != nil {
					return e
				}
			}
			row[key] = strconv.Itoa(count)
		} else {
			if e := r.skip(0); e != nil {
				return e
			}
			delete(row, key)
		}
	default:
		r.at = start
		if err := r.skip(0); err != nil {
			return err
		}
		delete(row, key)
	}
	return nil
}

// nextManagedRaw never switches decoding paths after a READ has consumed (or
// possibly consumed) a page. Preserve the old cursor when framing cannot prove
// its replacement, so Close can still attempt cleanup on the original node.
func (c *aggCursor) nextManagedRaw(ctx context.Context) ([]aggRow, error) {
	defer c.releaseRawFrame()
	raw, err := c.readRawFrame(ctx, "FT.CURSOR", "READ", c.index, c.cursor, "COUNT", c.count)
	if err != nil {
		c.close(ctx)
		if strings.Contains(err.Error(), "Cursor not found") {
			return nil, errorf(adbc.StatusIO, "the query's cursor expired: Redis deletes a cursor that isn't read for its idle time (300 seconds by default). Read results sooner, or set %s=false", OptionStringStreamResults)
		}
		return nil, wrapRedis(err, "FT.CURSOR READ failed")
	}
	rows, cursor, warning, err := c.parseRawFrame(ctx, raw)
	if err == nil || cursor != 0 {
		c.cursor = cursor
	}
	if err == nil && c.snapshot && warning {
		err = errorf(adbc.StatusIO, "snapshot cursor returned a partial-result warning")
	}
	if err != nil {
		c.close(ctx)
		return nil, err
	}
	return rows, nil
}

// RESP3 attributes annotate the following value; they do not occupy a result
// position. RawCmd retains them, while go-redis's generic reader discards them.
// Keep this handling local to managed frames and bound both attribute chains and
// nested containers before interpreting any rows or cursor IDs.
type managedRESP struct{ keyRESP }

func (r *managedRESP) attributes(depth int) error {
	for r.at < len(r.data) && r.data[r.at] == '|' {
		if depth > 64 {
			return fmt.Errorf("RESP nesting limit")
		}
		n, err := r.keyRESP.count('|')
		if err != nil {
			return err
		}
		if n > (len(r.data)-r.at)/2 {
			return fmt.Errorf("invalid RESP attribute size")
		}
		for range n {
			if err := r.skip(depth + 1); err != nil {
				return err
			}
			if err := r.skip(depth + 1); err != nil {
				return err
			}
		}
		depth++
	}
	return nil
}
func (r *managedRESP) line() (byte, []byte, error) {
	if err := r.attributes(0); err != nil {
		return 0, nil, err
	}
	return r.keyRESP.line()
}
func (r *managedRESP) count(kind byte) (int, error) {
	if err := r.attributes(0); err != nil {
		return 0, err
	}
	return r.keyRESP.count(kind)
}
func (r *managedRESP) text() (string, error) {
	value, err := r.textBytes()
	return string(value), err
}

// textBytes is a transient view for field-name slot lookup. Only the owned
// string wrapper above may hand a text value to a retaining consumer.
func (r *managedRESP) textBytes() ([]byte, error) {
	if err := r.attributes(0); err != nil {
		return nil, err
	}
	kind, line, err := r.keyRESP.line()
	if err != nil {
		return nil, err
	}
	if kind == '+' {
		return line, nil
	}
	if kind == '=' {
		n, err := strconv.Atoi(string(line))
		if err != nil || n < 4 || n > len(r.data)-r.at-2 {
			return nil, fmt.Errorf("invalid verbatim string length")
		}
		if r.data[r.at+3] != ':' || r.data[r.at+n] != '\r' || r.data[r.at+n+1] != '\n' {
			return nil, fmt.Errorf("invalid verbatim string")
		}
		value := r.data[r.at+4 : r.at+n]
		r.at += n + 2
		return value, nil
	}
	if kind != '$' {
		return nil, fmt.Errorf("unexpected key RESP type %q", kind)
	}
	n, err := strconv.Atoi(string(line))
	if err != nil || n < 0 || n > len(r.data)-r.at-2 {
		return nil, fmt.Errorf("invalid RESP string length")
	}
	if r.data[r.at+n] != '\r' || r.data[r.at+n+1] != '\n' {
		return nil, fmt.Errorf("invalid RESP string terminator")
	}
	value := r.data[r.at : r.at+n]
	r.at += n + 2
	return value, nil
}

func (r *managedRESP) skip(depth int) error {
	if depth > 64 {
		return fmt.Errorf("RESP nesting limit")
	}
	if err := r.attributes(depth); err != nil {
		return err
	}
	kind, line, err := r.keyRESP.line()
	if err != nil {
		return err
	}
	switch kind {
	case '+', '-', ':', ',', '(', '#', '_':
		return nil
	case '$', '!', '=':
		n, err := strconv.Atoi(string(line))
		if err != nil || n < -1 {
			return fmt.Errorf("invalid RESP blob length")
		}
		if n == -1 {
			return nil
		}
		if n > len(r.data)-r.at-2 || r.data[r.at+n] != '\r' || r.data[r.at+n+1] != '\n' {
			return fmt.Errorf("invalid RESP blob")
		}
		r.at += n + 2
		return nil
	case '*', '~', '>', '%':
		n, err := strconv.Atoi(string(line))
		if err != nil || n < -1 {
			return fmt.Errorf("invalid RESP container length")
		}
		if n == -1 {
			return nil
		}
		if n > len(r.data)-r.at {
			return fmt.Errorf("invalid RESP container size")
		}
		if kind == '%' {
			if n > (len(r.data)-r.at)/2 {
				return fmt.Errorf("invalid RESP map size")
			}
			n *= 2
		}
		for range n {
			if err := r.skip(depth + 1); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported RESP type %q", kind)
	}
}
func (r *managedRESP) warning(depth int) (bool, error) {
	if depth > 64 {
		return true, fmt.Errorf("RESP nesting limit")
	}
	if err := r.attributes(depth); err != nil {
		return true, err
	}
	probe := *r
	kind, line, err := probe.line()
	if err != nil {
		return true, err
	}
	if kind == '_' || (kind == '$' || kind == '*') && string(line) == "-1" {
		*r = probe
		return depth != 0, nil
	}
	switch kind {
	case '$', '+', '=':
		text, err := r.text()
		return text != "None", err
	case '*', '~', '>':
		n, err := r.count(kind)
		if err != nil {
			return true, err
		}
		warning := false
		for range n {
			w, err := r.warning(depth + 1)
			if err != nil {
				return true, err
			}
			warning = warning || w
		}
		return warning, nil
	default:
		return true, r.skip(depth)
	}
}

const managedRawRetainedBytes = 16 << 20

// The command and cursor share one frame buffer, consumed only once. The
// built-in RawWriteToCmd NoRetry protects partial writes and unknown outcomes.
// A command wrapper keeps that frame's ownership visible to transport hooks.
type managedRawFrameCmd struct {
	*goredis.RawWriteToCmd
	frame *bytes.Buffer
}

func (c *aggCursor) readRawFrame(ctx context.Context, args ...any) ([]byte, error) {
	if c.rawFrame == nil {
		c.rawFrame = new(bytes.Buffer)
	}
	c.rawFrame.Reset()
	cmd := managedRawFrameCmd{goredis.NewRawWriteToCmd(ctx, c.rawFrame, args...), c.rawFrame}
	phase := addressDiscoveryPhases(ctx)
	var start time.Time
	if phase != nil {
		start = time.Now()
	}
	_ = c.node.c.Process(ctx, cmd)
	if phase != nil && len(args) > 0 {
		switch args[0] {
		case "FT.AGGREGATE":
			phase.aggregateNanos.Add(time.Since(start).Nanoseconds())
			phase.aggregateCalls.Add(1)
		case "FT.CURSOR":
			phase.cursorNanos.Add(time.Since(start).Nanoseconds())
			phase.cursorCalls.Add(1)
		}
	}
	if _, err := cmd.Result(); err != nil {
		return nil, err
	}
	raw := cmd.frame.Bytes()
	return raw, rawSearchReplyError(raw)
}

// Every decoded row string owns its bytes before the next frame reuses this
// storage. Retain at most 16 MiB per cursor and discard exceptional large frames;
// no frame capacity is pooled globally or retained after cursor Close.
func (c *aggCursor) releaseRawFrame() {
	if c.rawFrame != nil {
		if c.rawFrame.Cap() > managedRawRetainedBytes {
			c.rawFrame = nil
		} else {
			c.rawFrame.Reset()
		}
	}
}
