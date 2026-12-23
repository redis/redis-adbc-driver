// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License").
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

type arrowSearchWire struct {
	net.Conn
	reader   *bufio.Reader
	writer   *bufio.Writer
	frame    [32]byte
	timeouts timeouts
	stop     func() bool
}

func (w *arrowSearchWire) watch(ctx context.Context) {
	w.stop = context.AfterFunc(ctx, func() { _ = w.Conn.Close() })
}

func (w *arrowSearchWire) Close() error {
	w.stop()
	return w.Conn.Close()
}

func (c *connectionImpl) dialArrowSearch(ctx context.Context, t timeouts) (*arrowSearchWire, error) {
	return dialRedisWire(ctx, c.clientCfg.single, c.clientCfg.clientVersion, t, false)
}

func dialRedisWire(ctx context.Context, opts *goredis.Options, clientVersion string, t timeouts, useConfiguredDialer bool) (*arrowSearchWire, error) {
	network := opts.Network
	if network == "" {
		network = "tcp"
	}
	dialer := &net.Dialer{Timeout: t.dial}
	var conn net.Conn
	var err error
	if useConfiguredDialer && opts.Dialer != nil {
		conn, err = opts.Dialer(ctx, network, opts.Addr)
	} else if opts.TLSConfig == nil {
		conn, err = dialer.DialContext(ctx, network, opts.Addr)
	} else {
		tlsDialer := tls.Dialer{NetDialer: dialer, Config: opts.TLSConfig}
		conn, err = tlsDialer.DialContext(ctx, network, opts.Addr)
	}
	if err != nil {
		return nil, err
	}
	wire := &arrowSearchWire{Conn: conn, reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn), timeouts: t}
	wire.watch(ctx)
	args := []string{"HELLO", "3"}
	if opts.Username != "" || opts.Password != "" {
		user := opts.Username
		if user == "" {
			user = "default"
		}
		args = append(args, "AUTH", user, opts.Password)
	}
	if err = wire.hello(ctx, args); err != nil {
		wire.Close()
		// Never include an authentication reply that could echo a credential.
		return nil, errorf(adbc.StatusIO, "direct Redis connection could not negotiate RESP3 or authenticate")
	}
	if opts.DB != 0 {
		if err := wire.send(ctx, []string{"SELECT", strconv.Itoa(opts.DB)}); err != nil {
			wire.Close()
			return nil, err
		}
		kind, header, err := wire.header()
		if err != nil || kind != '+' || header != "OK" {
			wire.Close()
			return nil, errorf(adbc.StatusIO, "direct Redis connection could not select the database")
		}
	}
	if clientVersion != "" {
		if err := wire.sendClientIdentity(ctx, clientVersion); err != nil {
			wire.Close()
			return nil, err
		}
	}
	return wire, nil
}

func (w *arrowSearchWire) sendClientIdentity(ctx context.Context, version string) error {
	identity := newClientIdentity(true, version).commands()
	if err := w.sendDirect(ctx, identity); err != nil {
		return err
	}
	for range identity {
		kind, result, err := w.header()
		if _, refused := err.(arrowSearchServerError); refused {
			continue
		}
		if err != nil {
			return err
		}
		if kind != '+' || result != "OK" {
			return errArrowSearchRESP
		}
	}
	return nil
}

func (w *arrowSearchWire) send(ctx context.Context, args []string) error {
	deadline := func(timeout time.Duration) time.Time {
		var d time.Time
		if timeout > 0 {
			d = time.Now().Add(timeout)
		}
		if limit, ok := ctx.Deadline(); ok && (d.IsZero() || limit.Before(d)) {
			return limit
		}
		return d
	}
	if err := w.SetWriteDeadline(deadline(w.timeouts.write)); err != nil {
		return err
	}
	if err := writeRESPCommand(w.writer, args, w.frame[:]); err != nil {
		return err
	}
	if err := w.writer.Flush(); err != nil {
		return err
	}
	return w.SetReadDeadline(deadline(w.timeouts.read))
}

// writeRESPCommand keeps RESP framing allocation-free even when every scan
// request names hundreds of physical rows.
func writeRESPCommand(writer *bufio.Writer, args []string, scratch []byte) error {
	writeCount := func(prefix byte, count int) error {
		frame := strconv.AppendInt(append(scratch[:0], prefix), int64(count), 10)
		_, err := writer.Write(append(frame, '\r', '\n'))
		return err
	}
	if err := writeCount('*', len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if err := writeCount('$', len(arg)); err != nil {
			return err
		}
		if _, err := writer.WriteString(arg); err != nil {
			return err
		}
		if _, err := writer.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return nil
}

var errArrowSearchRESP = errors.New("invalid ARROW.SEARCH RESP3 reply")

func (w *arrowSearchWire) header() (byte, string, error) {
	line, err := w.reader.ReadSlice('\n')
	if err != nil {
		return 0, "", err
	}
	if len(line) < 3 || line[len(line)-2] != '\r' {
		return 0, "", errArrowSearchRESP
	}
	if line[0] == '-' {
		return 0, "", arrowSearchServerError(string(line[1 : len(line)-2]))
	}
	return line[0], string(line[1 : len(line)-2]), nil
}

func respSize(header string, limit int) (int, error) {
	size, err := strconv.Atoi(header)
	if err != nil || size < 0 || size > limit {
		return 0, errArrowSearchRESP
	}
	return size, nil
}

func (w *arrowSearchWire) bulk(length int) ([]byte, error) {
	data := make([]byte, length+2)
	if _, err := io.ReadFull(w.reader, data); err != nil {
		return nil, err
	}
	if data[length] != '\r' || data[length+1] != '\n' {
		return nil, errArrowSearchRESP
	}
	return data[:length], nil
}

func (w *arrowSearchWire) hello(ctx context.Context, args []string) error {
	if err := w.send(ctx, args); err != nil {
		return err
	}
	kind, header, err := w.header()
	if err != nil || kind != '%' {
		return errArrowSearchRESP
	}
	count, err := respSize(header, 32)
	if err != nil {
		return err
	}
	verified := false
	budget := 1024
	for range count {
		key, err := w.helloValue(0, &budget)
		if err != nil {
			return err
		}
		value, err := w.helloValue(0, &budget)
		if err != nil {
			return err
		}
		if key == "proto" {
			verified = value == "3"
		}
	}
	if !verified {
		return errArrowSearchRESP
	}
	return nil
}

// Read only the types used in HELLO, with a small cumulative item budget.
func (w *arrowSearchWire) helloValue(depth int, budget *int) (string, error) {
	if depth > 6 || *budget == 0 {
		return "", errArrowSearchRESP
	}
	*budget--
	kind, header, err := w.header()
	if err != nil {
		return "", err
	}
	switch kind {
	case '+', ':', '_', '#':
		return header, nil
	case '$':
		size, err := respSize(header, 4096)
		if err != nil {
			return "", err
		}
		value, err := w.bulk(size)
		return string(value), err
	case '*', '%', '~':
		count, err := respSize(header, *budget)
		if err != nil {
			return "", err
		}
		if kind == '%' {
			count *= 2
		}
		for range count {
			if _, err := w.helloValue(depth+1, budget); err != nil {
				return "", err
			}
		}
		return "", nil
	default:
		return "", errArrowSearchRESP
	}
}

func (w *arrowSearchWire) requestIPC(ctx context.Context, args []string, limit int) ([]byte, error) {
	if err := w.send(ctx, args); err != nil {
		return nil, err
	}
	return w.readIPC(args[0], limit)
}

func (w *arrowSearchWire) readIPC(command string, limit int) ([]byte, error) {
	kind, header, err := w.header()
	if err != nil {
		return nil, err
	}
	if kind != '$' {
		return nil, errArrowSearchRESP
	}
	size, err := respSize(header, limit)
	if err != nil {
		return nil, errorf(adbc.StatusInvalidData, "%s result exceeds its byte budget or has an invalid length", command)
	}
	return w.bulk(size)
}

type arrowSearchServerError string

func (e arrowSearchServerError) Error() string { return string(e) }

func arrowSearchIOError(ctx context.Context, err error) error {
	if ctxErr := cancelled(ctx); ctxErr != nil {
		return ctxErr
	}
	var status adbc.Error
	if errors.As(err, &status) {
		return status
	}
	var server arrowSearchServerError
	if errors.As(err, &server) {
		message := strings.ToLower(server.Error())
		switch {
		case strings.Contains(message, "noperm"):
			return errorf(adbc.StatusUnauthorized, "ARROW.SEARCH: %s", server)
		case strings.Contains(message, "unknown command"):
			return errorf(adbc.StatusNotImplemented, "ARROW.SEARCH requires the Apache Arrow Redis module and Redis Query Engine")
		}
	}
	return errorf(adbc.StatusIO, "ARROW.SEARCH: %v", err)
}

func decodeArrowSearchPage(payload []byte, p arrowSearchPlan, limit int64, haveKey bool, lastKey *int64, mem memory.Allocator) (arrow.RecordBatch, error) {
	reader, err := ipc.NewReader(bytes.NewReader(payload), ipc.WithAllocator(mem),
		ipc.WithMetadataSizeLimit(arrowSearchMaxPageBytes), ipc.WithBodySizeLimit(arrowSearchMaxPageBytes))
	if err != nil {
		return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.SEARCH stream: %v", err)
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != len(p.args)/3+1 || schema.Field(0).Name != "__key" ||
		!arrow.TypeEqual(schema.Field(0).Type, arrow.BinaryTypes.Binary) {
		return nil, errorf(adbc.StatusInvalidData, "unexpected ARROW.SEARCH result schema")
	}
	for i, field := range p.schema.Fields() {
		remote := schema.Field(i + 1)
		if remote.Name != p.args[3*i+1] || !arrow.TypeEqual(remote.Type, field.Type) {
			return nil, errorf(adbc.StatusInvalidData, "unexpected ARROW.SEARCH result type for %q", field.Name)
		}
	}
	if !reader.Next() {
		if err := reader.Err(); err != nil {
			return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.SEARCH page: %v", err)
		}
		return nil, nil
	}
	result := reader.RecordBatch()
	if result.NumRows() > limit {
		return nil, errorf(adbc.StatusInvalidData, "ARROW.SEARCH exceeded the requested page size")
	}
	if p.pageColumn >= 0 {
		sort, ok := result.Column(p.pageColumn + 1).(*array.Int64)
		if !ok || sort.NullN() != 0 {
			return nil, errorf(adbc.StatusInvalidData, "ARROW.SEARCH unique_sort must contain non-null BIGINT values")
		}
		for _, key := range sort.Int64Values() {
			if key <= -exactDoubleLimit || key >= exactDoubleLimit ||
				(haveKey && ((!p.desc && key <= *lastKey) || (p.desc && key >= *lastKey))) {
				return nil, errorf(adbc.StatusInvalidData, "ARROW.SEARCH unique_sort is not unique, ordered, and within the exact integer range")
			}
			*lastKey, haveKey = key, true
		}
	}
	projected := array.NewRecordBatch(p.schema, result.Columns()[1:1+p.schema.NumFields()], result.NumRows())
	if reader.Next() || reader.Err() != nil {
		projected.Release()
		return nil, errorf(adbc.StatusInvalidData, "expected one Arrow batch per ARROW.SEARCH page")
	}
	return projected, nil
}
