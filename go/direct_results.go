// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func directResultCommand(cmd goredis.Cmder) goredis.Cmder {
	switch c := cmd.(type) {
	case onceCmd:
		return c.Cmd
	case onceRawCmd:
		return c.RawCmd
	case unmanagedProjectionCmd:
		return directResultCommand(c.Cmder)
	case snapshotFencedCommand:
		return directResultCommand(c.Cmder)
	case snapshotSearchOnce:
		return directResultCommand(c.Cmder)
	case snapshotMissingCountCmd:
		return c.IntCmd
	case snapshotMissingScoreCmd:
		return c.FloatCmd
	default:
		return cmd
	}
}

func isDirectRaw(cmd goredis.Cmder) bool {
	switch directResultCommand(cmd).(type) {
	case *goredis.RawCmd, managedRawFrameCmd:
		return true
	default:
		return false
	}
}

func setDirectResult(cmd goredis.Cmder, value any, raw []byte) (err error) {
	defer func() { cmd.SetErr(err) }()
	if e, ok := value.(directRedisError); ok {
		return e
	}
	target := directResultCommand(cmd)
	if value == nil {
		if b, ok := target.(*goredis.BoolCmd); ok && target.Name() == "set" {
			b.SetVal(false)
			return nil
		}
		return goredis.Nil
	}
	switch c := target.(type) {
	case *goredis.RawCmd:
		c.SetVal(raw)
		return nil
	case managedRawFrameCmd:
		n, err := c.frame.Write(raw)
		c.SetVal(int64(n))
		return err
	case *goredis.Cmd:
		c.SetVal(value)
		return nil
	case *goredis.StatusCmd:
		if x, ok := value.(string); ok {
			c.SetVal(x)
			return nil
		}
	case *goredis.StringCmd:
		if x, ok := value.(string); ok {
			c.SetVal(x)
			return nil
		}
	case *goredis.SliceCmd:
		if x, ok := value.([]any); ok {
			c.SetVal(x)
			return nil
		}
	case *goredis.IntCmd:
		if x, ok := value.(int64); ok {
			c.SetVal(x)
			return nil
		}
		if x, ok := value.(string); ok {
			n, e := strconv.ParseInt(x, 10, 64)
			if e == nil {
				c.SetVal(n)
				return nil
			}
		}
	case *goredis.FloatCmd:
		if x, ok := value.(float64); ok {
			c.SetVal(x)
			return nil
		}
		if x, ok := value.(string); ok {
			n, e := strconv.ParseFloat(x, 64)
			if e == nil {
				c.SetVal(n)
				return nil
			}
		}
	case *goredis.BoolCmd:
		switch x := value.(type) {
		case bool:
			c.SetVal(x)
			return nil
		case int64:
			c.SetVal(x == 1)
			return nil
		case string:
			if x == "OK" {
				c.SetVal(true)
				return nil
			}
		}
	case *goredis.StringSliceCmd:
		if result, ok := directStringSlice(value); ok {
			c.SetVal(result)
			return nil
		}
	case *goredis.MapStringStringCmd:
		if result, ok := directStringMap(value); ok {
			c.SetVal(result)
			return nil
		}
	case *goredis.ScanCmd:
		if x, ok := value.([]any); ok && len(x) == 2 {
			if pos, ok := x[0].(string); ok {
				cursor, e := strconv.ParseUint(pos, 10, 64)
				if rows, ok := directStringSlice(x[1]); e == nil && ok {
					c.SetVal(rows, cursor)
					return nil
				}
			}
		}
	case *goredis.TimeCmd:
		if x, ok := directStringSlice(value); ok && len(x) == 2 {
			seconds, e1 := strconv.ParseInt(x[0], 10, 64)
			micros, e2 := strconv.ParseInt(x[1], 10, 64)
			if e1 == nil && e2 == nil {
				c.SetVal(time.Unix(seconds, micros*1000))
				return nil
			}
		}
	}
	return fmt.Errorf("unsupported %s reply %T for %T", cmd.Name(), value, target)
}

func directStringSlice(value any) ([]string, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		out[i] = text
	}
	return out, true
}

func directStringMap(value any) (map[string]string, bool) {
	add := func(out map[string]string, key, value any) bool {
		k, kOK := key.(string)
		v, vOK := value.(string)
		if !kOK || !vOK {
			return false
		}
		out[k] = v
		return true
	}
	switch x := value.(type) {
	case map[any]any:
		out := make(map[string]string, len(x))
		for k, v := range x {
			if !add(out, k, v) {
				return nil, false
			}
		}
		return out, true
	case []any:
		if len(x)%2 != 0 {
			return nil, false
		}
		out := make(map[string]string, len(x)/2)
		for i := 0; i < len(x); i += 2 {
			if !add(out, x[i], x[i+1]) {
				return nil, false
			}
		}
		return out, true
	default:
		return nil, false
	}
}
