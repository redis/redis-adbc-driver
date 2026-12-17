package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// MONITOR is enabled only in separately marked, untimed shape probes. Raw
// commands/keys/values are never journaled; only names, row counts and sizes.
type shapeMonitor struct {
	conn   net.Conn
	result chan monitorResult
	token  string
}
type monitorResult struct {
	shapes []commandShape
	err    error
}

func writeRESP(w io.Writer, args ...string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
func (r *redisRunner) startMonitor(ctx context.Context) (*shapeMonitor, error) {
	o := r.c.Options()
	c, err := net.DialTimeout("tcp", o.Addr, 10*time.Second)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(5 * time.Minute))
	reader := bufio.NewReader(c)
	auth := []string{"AUTH", o.Username, o.Password}
	if o.Username == "" {
		auth = []string{"AUTH", o.Password}
	}
	if err = writeRESP(c, auth...); err != nil {
		c.Close()
		return nil, err
	}
	line, err := reader.ReadString('\n')
	if err != nil || line != "+OK\r\n" {
		c.Close()
		return nil, fmt.Errorf("monitor authentication failed")
	}
	if err = writeRESP(c, "MONITOR"); err != nil {
		c.Close()
		return nil, err
	}
	line, err = reader.ReadString('\n')
	if err != nil || line != "+OK\r\n" {
		c.Close()
		return nil, fmt.Errorf("MONITOR unavailable")
	}
	m := &shapeMonitor{c, make(chan monitorResult, 1), fmt.Sprintf("shape-barrier-%d", time.Now().UnixNano())}
	go func() {
		var shapes []commandShape
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				m.result <- monitorResult{err: e}
				return
			}
			shape, first, e := monitorShape(line)
			if e != nil {
				m.result <- monitorResult{err: e}
				return
			}
			if first[0] == "ECHO" && first[1] == m.token {
				m.result <- monitorResult{shapes: shapes}
				return
			}
			if shape.Command != "" {
				shapes = append(shapes, shape)
			}
		}
	}()
	return m, nil
}
func (m *shapeMonitor) finish(ctx context.Context, r *redisRunner) ([]commandShape, error) {
	defer m.conn.Close()
	if err := r.c.Echo(ctx, m.token).Err(); err != nil {
		return nil, err
	}
	select {
	case result := <-m.result:
		return result.shapes, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("monitor barrier timed out")
	}
}
func monitorShape(line string) (commandShape, [2]string, error) {
	var first [2]string
	i := strings.Index(line, "] ")
	if i < 0 {
		return commandShape{}, first, nil
	}
	s := strings.TrimSpace(line[i+2:])
	var lengths []int
	for len(s) > 0 {
		if s[0] != '"' {
			return commandShape{}, first, fmt.Errorf("invalid MONITOR frame")
		}
		end, n := 1, 0
		for end < len(s) && s[end] != '"' {
			if s[end] == '\\' {
				end++
				if end >= len(s) {
					return commandShape{}, first, fmt.Errorf("truncated MONITOR escape")
				}
				if s[end] == 'x' {
					if end+2 >= len(s) {
						return commandShape{}, first, fmt.Errorf("truncated hex escape")
					}
					end += 2
				}
			}
			n++
			end++
		}
		if end >= len(s) {
			return commandShape{}, first, fmt.Errorf("unterminated MONITOR argument")
		}
		if len(lengths) < 2 {
			value, err := strconv.Unquote(s[:end+1])
			if err != nil {
				return commandShape{}, first, err
			}
			first[len(lengths)] = value
		}
		lengths = append(lengths, n)
		s = strings.TrimSpace(s[end+1:])
	}
	first[0] = strings.ToUpper(first[0])
	firstKey := 0
	switch first[0] {
	case "ARROW.HSET.TYPED", "ARROW.HSET", "ARROW.HSET.IPC", "ARROW.JSON.SET":
		firstKey = 2
	case "ARROW.HSET.TYPED.IF", "ARROW.HSET.IF":
		firstKey = 6
	case "ARROW.HMGET", "ARROW.HMGET.WIDE", "ARROW.HMGET.PRESENT":
		firstKey = 2
	case "ARROW.HMGET.TYPED":
		firstKey = 3
	default:
		return commandShape{}, first, nil
	}
	if len(lengths) < firstKey {
		return commandShape{}, first, fmt.Errorf("short monitored module command")
	}
	bytes := 0
	for _, n := range lengths[1:] {
		bytes += n
	}
	return commandShape{first[0], len(lengths) - firstKey, bytes}, first, nil
}
