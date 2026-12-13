// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

const directRESPBudget = 128 << 20

type directRedisError string

func (e directRedisError) Error() string { return string(e) }
func (directRedisError) RedisError()     {}

type directReplyReader struct {
	input *bufio.Reader
	left  int
	raw   []byte
	keep  bool
}

func (r *directReplyReader) capture(data []byte) error {
	if len(data) > r.left {
		return errors.New("Redis reply exceeds byte budget")
	}
	r.left -= len(data)
	if r.keep {
		r.raw = append(r.raw, data...)
	}
	return nil
}

func (r *directReplyReader) reply(depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("Redis reply exceeds nesting limit")
	}
	line, err := r.input.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 3 || line[len(line)-2] != '\r' {
		return nil, errors.New("invalid Redis reply header")
	}
	if err := r.capture(line); err != nil {
		return nil, err
	}
	kind := line[0]
	value := line[1 : len(line)-2]
	switch kind {
	case '+', '(':
		return string(value), nil
	case '-':
		return directRedisError(string(value)), nil
	case ':':
		return strconv.ParseInt(string(value), 10, 64)
	case ',':
		return strconv.ParseFloat(string(value), 64)
	case '#':
		switch string(value) {
		case "t":
			return true, nil
		case "f":
			return false, nil
		}
	case '_':
		if len(value) == 0 {
			return nil, nil
		}
	case '$', '=', '!':
		size, err := strconv.Atoi(string(value))
		if err == nil && kind == '$' && size == -1 {
			return nil, nil
		}
		if err != nil || size < 0 || size > r.left-2 {
			return nil, errors.New("invalid Redis bulk length")
		}
		body := make([]byte, size+2)
		if _, err := io.ReadFull(r.input, body); err != nil {
			return nil, err
		}
		if body[size] != '\r' || body[size+1] != '\n' {
			return nil, errors.New("invalid Redis bulk terminator")
		}
		if err := r.capture(body); err != nil {
			return nil, err
		}
		switch kind {
		case '!':
			return directRedisError(string(body[:size])), nil
		case '=':
			if size < 4 || body[3] != ':' {
				return nil, errors.New("invalid Redis verbatim string")
			}
			return string(body[4:size]), nil
		default:
			return string(body[:size]), nil
		}
	case '*', '~', '%', '|':
		count, err := strconv.Atoi(string(value))
		if err == nil && kind == '*' && count == -1 {
			return nil, nil
		}
		if err != nil || count < 0 || count > 1<<20 || count > r.left/3 {
			return nil, errors.New("invalid Redis aggregate length")
		}
		if kind == '%' || kind == '|' {
			m := make(map[any]any, count)
			for range count {
				key, err := r.reply(depth + 1)
				if err != nil {
					return nil, err
				}
				switch key.(type) {
				case nil, string, int64, float64, bool:
				default:
					return nil, errors.New("unexpected Redis map key")
				}
				v, err := r.reply(depth + 1)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
			if kind == '|' {
				return r.reply(depth + 1)
			}
			return m, nil
		}
		items := make([]any, count)
		for i := range items {
			items[i], err = r.reply(depth + 1)
			if err != nil {
				return nil, err
			}
		}
		return items, nil
	}
	return nil, fmt.Errorf("unexpected Redis reply type %q", kind)
}

func directDeadline(ctx context.Context, limit time.Duration) time.Time {
	deadline, ok := ctx.Deadline()
	if limit > 0 {
		next := time.Now().Add(limit)
		if !ok || next.Before(deadline) {
			return next
		}
	}
	return deadline
}

func (w *arrowSearchWire) sendDirect(ctx context.Context, requests [][]string) error {
	_, err := w.sendDirectWithReadDeadline(ctx, requests)
	return err
}

func (w *arrowSearchWire) sendDirectWithReadDeadline(ctx context.Context, requests [][]string) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	if err := w.SetWriteDeadline(directDeadline(ctx, w.timeouts.write)); err != nil {
		return time.Time{}, err
	}
	for _, args := range requests {
		if err := writeRESPCommand(w.writer, args, w.frame[:]); err != nil {
			return time.Time{}, err
		}
	}
	if err := w.writer.Flush(); err != nil {
		return time.Time{}, err
	}
	readDeadline := directDeadline(ctx, w.timeouts.read)
	return readDeadline, w.SetReadDeadline(readDeadline)
}

func (w *arrowSearchWire) readDirect(keepRaw bool) (any, []byte, error) {
	reader := directReplyReader{input: w.reader, left: directRESPBudget, keep: keepRaw}
	reply, err := reader.reply(0)
	return reply, reader.raw, err
}

func dialDirectSocket(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	if network == "" {
		network = "tcp"
	}
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, network, addr)
}
