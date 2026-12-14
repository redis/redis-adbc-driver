// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Both backends expose the same command result values to the SQL store.
// The direct backend only uses these values. It never opens a go-redis client.
type directCommandSet struct {
	goredis.StatefulCmdable // Only the store's explicitly implemented command set is exposed.
	process                 func(context.Context, goredis.Cmder) error
}

func directCommand[T goredis.Cmder](ctx context.Context, c directCommandSet, cmd T) T {
	_ = c.process(ctx, cmd)
	return cmd
}

func appendRedisStrings(args []any, values []string) []any {
	for _, value := range values {
		args = append(args, value)
	}
	return args
}

func (c directCommandSet) Ping(ctx context.Context) *goredis.StatusCmd {
	return directCommand(ctx, c, goredis.NewStatusCmd(ctx, "ping"))
}

func (c directCommandSet) DBSize(ctx context.Context) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "dbsize"))
}

func (c directCommandSet) Get(ctx context.Context, key string) *goredis.StringCmd {
	return directCommand(ctx, c, goredis.NewStringCmd(ctx, "get", key))
}

func (c directCommandSet) GetRange(ctx context.Context, key string, start int64, end int64) *goredis.StringCmd {
	return directCommand(ctx, c, goredis.NewStringCmd(ctx, "getrange", key, start, end))
}

func (c directCommandSet) Dump(ctx context.Context, key string) *goredis.StringCmd {
	return directCommand(ctx, c, goredis.NewStringCmd(ctx, "dump", key))
}

func (c directCommandSet) Type(ctx context.Context, key string) *goredis.StatusCmd {
	return directCommand(ctx, c, goredis.NewStatusCmd(ctx, "type", key))
}

func (c directCommandSet) Incr(ctx context.Context, key string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "incr", key))
}

func (c directCommandSet) IncrBy(ctx context.Context, key string, increment int64) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "incrby", key, increment))
}

func (c directCommandSet) HGet(ctx context.Context, key string, field string) *goredis.StringCmd {
	return directCommand(ctx, c, goredis.NewStringCmd(ctx, "hget", key, field))
}

func (c directCommandSet) HExists(ctx context.Context, key string, field string) *goredis.BoolCmd {
	return directCommand(ctx, c, goredis.NewBoolCmd(ctx, "hexists", key, field))
}

func (c directCommandSet) HGetAll(ctx context.Context, key string) *goredis.MapStringStringCmd {
	return directCommand(ctx, c, goredis.NewMapStringStringCmd(ctx, "hgetall", key))
}

func (c directCommandSet) HKeys(ctx context.Context, key string) *goredis.StringSliceCmd {
	return directCommand(ctx, c, goredis.NewStringSliceCmd(ctx, "hkeys", key))
}

func (c directCommandSet) HLen(ctx context.Context, key string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "hlen", key))
}

func (c directCommandSet) HStrLen(ctx context.Context, key string, field string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "hstrlen", key, field))
}

func (c directCommandSet) HIncrBy(ctx context.Context, key string, field string, increment int64) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "hincrby", key, field, increment))
}

func (c directCommandSet) SCard(ctx context.Context, key string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "scard", key))
}

func (c directCommandSet) SIsMember(ctx context.Context, key string, member any) *goredis.BoolCmd {
	return directCommand(ctx, c, goredis.NewBoolCmd(ctx, "sismember", key, member))
}

func (c directCommandSet) ZCard(ctx context.Context, key string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "zcard", key))
}

func (c directCommandSet) ZScore(ctx context.Context, key string, member string) *goredis.FloatCmd {
	return directCommand(ctx, c, goredis.NewFloatCmd(ctx, "zscore", key, member))
}

func (c directCommandSet) ZLexCount(ctx context.Context, key string, min string, max string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, "zlexcount", key, min, max))
}

func (c directCommandSet) ZRange(ctx context.Context, key string, start int64, stop int64) *goredis.StringSliceCmd {
	return directCommand(ctx, c, goredis.NewStringSliceCmd(ctx, "zrange", key, start, stop))
}

func (c directCommandSet) Time(ctx context.Context) *goredis.TimeCmd {
	return directCommand(ctx, c, goredis.NewTimeCmd(ctx, "time"))
}

func (c directCommandSet) Del(ctx context.Context, keys ...string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, appendRedisStrings([]any{"del"}, keys)...))
}

func (c directCommandSet) Exists(ctx context.Context, keys ...string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, appendRedisStrings([]any{"exists"}, keys)...))
}

func (c directCommandSet) Info(ctx context.Context, sections ...string) *goredis.StringCmd {
	return directCommand(ctx, c, goredis.NewStringCmd(ctx, appendRedisStrings([]any{"info"}, sections)...))
}

func (c directCommandSet) HDel(ctx context.Context, key string, fields ...string) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, appendRedisStrings([]any{"hdel", key}, fields)...))
}

func (c directCommandSet) HMGet(ctx context.Context, key string, fields ...string) *goredis.SliceCmd {
	return directCommand(ctx, c, goredis.NewSliceCmd(ctx, appendRedisStrings([]any{"hmget", key}, fields)...))
}

func directVariadicArgs(args []any, values []any) []any {
	for _, value := range values {
		switch v := value.(type) {
		case []string:
			args = appendRedisStrings(args, v)
		case []any:
			args = append(args, v...)
		case map[string]string:
			for field, data := range v {
				args = append(args, field, data)
			}
		case map[string]any:
			for field, data := range v {
				args = append(args, field, data)
			}
		default:
			args = append(args, value)
		}
	}
	return args
}

func (c directCommandSet) SAdd(ctx context.Context, key string, values ...any) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, directVariadicArgs([]any{"sadd", key}, values)...))
}

func (c directCommandSet) SRem(ctx context.Context, key string, values ...any) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, directVariadicArgs([]any{"srem", key}, values)...))
}

func (c directCommandSet) HSet(ctx context.Context, key string, values ...any) *goredis.IntCmd {
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, directVariadicArgs([]any{"hset", key}, values)...))
}

func (c directCommandSet) Do(ctx context.Context, args ...any) *goredis.Cmd {
	return directCommand(ctx, c, goredis.NewCmd(ctx, args...))
}

func (c directCommandSet) ConfigGet(ctx context.Context, parameter string) *goredis.MapStringStringCmd {
	return directCommand(ctx, c, goredis.NewMapStringStringCmd(ctx, "config", "get", parameter))
}

func directSetArgs(key string, value any, ttl time.Duration) []any {
	args := []any{"set", key, value}
	if ttl == goredis.KeepTTL {
		args = append(args, "keepttl")
	} else if ttl > 0 {
		args = append(args, "px", max(int64(1), ttl.Milliseconds()))
	}
	return args
}

func (c directCommandSet) Set(ctx context.Context, key string, value any, ttl time.Duration) *goredis.StatusCmd {
	return directCommand(ctx, c, goredis.NewStatusCmd(ctx, directSetArgs(key, value, ttl)...))
}

func (c directCommandSet) SetNX(ctx context.Context, key string, value any, ttl time.Duration) *goredis.BoolCmd {
	return directCommand(ctx, c, goredis.NewBoolCmd(ctx, append(directSetArgs(key, value, ttl), "nx")...))
}

func (c directCommandSet) SetXX(ctx context.Context, key string, value any, ttl time.Duration) *goredis.BoolCmd {
	return directCommand(ctx, c, goredis.NewBoolCmd(ctx, append(directSetArgs(key, value, ttl), "xx")...))
}

func (c directCommandSet) RestoreReplace(ctx context.Context, key string, ttl time.Duration, value string) *goredis.StatusCmd {
	return directCommand(ctx, c, goredis.NewStatusCmd(ctx, "restore", key, ttl.Milliseconds(), value, "replace"))
}

func (c directCommandSet) MemoryUsage(ctx context.Context, key string, samples ...int) *goredis.IntCmd {
	args := []any{"memory", "usage", key}
	if len(samples) > 0 {
		args = append(args, "samples", samples[0])
	}
	return directCommand(ctx, c, goredis.NewIntCmd(ctx, args...))
}

func (c directCommandSet) Scan(ctx context.Context, cursor uint64, match string, count int64) *goredis.ScanCmd {
	return c.ScanType(ctx, cursor, match, count, "")
}
func (c directCommandSet) ScanType(ctx context.Context, cursor uint64, match string, count int64, keyType string) *goredis.ScanCmd {
	args := directScanArgs([]any{"scan", cursor}, match, count)
	if keyType != "" {
		args = append(args, "type", keyType)
	}
	return directCommand(ctx, c, goredis.NewScanCmd(ctx, nil, args...))
}

func (c directCommandSet) SScan(ctx context.Context, key string, cursor uint64, match string, count int64) *goredis.ScanCmd {
	return directCommand(ctx, c, goredis.NewScanCmd(ctx, nil, directScanArgs([]any{"sscan", key, cursor}, match, count)...))
}

func directScanArgs(args []any, match string, count int64) []any {
	if match != "" {
		args = append(args, "match", match)
	}
	if count > 0 {
		args = append(args, "count", count)
	}
	return args
}

func (c directCommandSet) ZRangeArgs(ctx context.Context, z goredis.ZRangeArgs) *goredis.StringSliceCmd {
	args := []any{"zrange", z.Key, z.Start, z.Stop}
	if z.ByScore {
		args = append(args, "byscore")
	}
	if z.ByLex {
		args = append(args, "bylex")
	}
	if z.Rev {
		args = append(args, "rev")
	}
	if z.Offset != 0 || z.Count != 0 {
		args = append(args, "limit", z.Offset, z.Count)
	}
	return directCommand(ctx, c, goredis.NewStringSliceCmd(ctx, args...))
}

func (c directCommandSet) ZRangeByLex(ctx context.Context, key string, z *goredis.ZRangeBy) *goredis.StringSliceCmd {
	return c.ZRangeArgs(ctx, goredis.ZRangeArgs{Key: key, Start: z.Min, Stop: z.Max, ByLex: true, Offset: z.Offset, Count: z.Count})
}
