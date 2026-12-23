// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/tls"
	"encoding"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// The shared store uses go-redis command envelopes on both paths. The direct
// client owns its sockets and fills those envelopes from its own RESP reader.
type directRedisClient struct {
	arrowSearchBridge, guardedHashRead, packedHashInsert, packedHashInsertIf bool
	moduleInfo                                                               *arrowModuleInfo
	flexHashReads                                                            bool // advertised by the Flex HASH-read package at connection open
	hashPresent, insertLimits                                                bool
	typedFilter, segmentProject, segmentScan                                 bool
	wideReadUnavailable, typedSourceUnavailable                              atomic.Bool
	hashWide, typedInsert, typedInsertIf, segmentTopK                        bool
	segmentJoinJoinedEqual                                                   bool
	typedHash                                                                bool
	directCommandSet
	cfg                                                                                                                                                                    *clientConfig
	timeouts                                                                                                                                                               timeouts
	pool                                                                                                                                                                   arrowSearchPool
	hooks                                                                                                                                                                  []goredis.Hook
	fixed                                                                                                                                                                  *arrowSearchWire // non-nil only on a WATCH callback
	segmentReduce, segmentGroup, segmentStar, segmentFused, segmentJoin, segmentCohort, segmentTableJoin, segmentMultiJoin, segmentGroupedMembership, segmentJoinExecution bool
	segmentDecimalCohort                                                                                                                                                   bool
	segmentJoinExpanded                                                                                                                                                    bool
	segmentJoinProjection, segmentJoinExpressions, segmentJoinConditionalSums, segmentJoinTextAny, segmentJoinWitness                                                      bool
	segmentJoinDateSets, segmentJoinIntRanges, segmentJoinAnti, segmentJoinIntegerSets, segmentJoinDrop, segmentJoinLocalIntegerOR, segmentJoinMixedWhere                  bool
	segmentJoinGroupMembership                                                                                                                                             bool
	segmentJoinBuildBitmap                                                                                                                                                 bool
	segmentJoinTypedGroups                                                                                                                                                 bool
	segmentCompositeIntermediate                                                                                                                                           bool
	segmentJoinMixedWherePrefix                                                                                                                                            bool
	segmentPositiveJoin                                                                                                                                                    bool
	segmentGroupCount, segmentGroupKeys                                                                                                                                    bool
	segmentPrefixKeys                                                                                                                                                      bool
	segmentKeyset, segmentKeyWitness, segmentPrefixAggregate, segmentRangeCount, segmentCompactKeyWitness                                                                  bool
	hashAggregate, hashAggregateBulk, hashFilter, hashFilterBitmap                                                                                                         bool // discovered before the endpoint is handed to the store
	hashFilterAntiBitmap                                                                                                                                                   bool
	hashAggregateDistinct                                                                                                                                                  bool
	segmentFactReduce, segmentProjectionWide                                                                                                                               bool
}

var _ goredis.UniversalClient = (*directRedisClient)(nil)

func newDirectRedisClient(cfg *clientConfig, t timeouts) *directRedisClient {
	c := &directRedisClient{cfg: cfg, timeouts: t}
	c.directCommandSet.process = c.Process
	return c
}

func (c *directRedisClient) AddHook(h goredis.Hook)        { c.hooks = append(c.hooks, h) }
func (c *directRedisClient) Close() error                  { c.pool.close(); return nil }
func (c *directRedisClient) PoolStats() *goredis.PoolStats { return &goredis.PoolStats{} }

func (c *directRedisClient) AutoPipeline() (*goredis.AutoPipeliner, error) {
	return nil, errors.New("direct transport requires explicit pipelines")
}
func (c *directRedisClient) AsyncAutoPipeline() (*goredis.AutoPipeliner, error) {
	return c.AutoPipeline()
}
func (c *directRedisClient) AutoPipelineWithOptions(*goredis.AutoPipelineOptions) (*goredis.AutoPipeliner, error) {
	return c.AutoPipeline()
}
func (c *directRedisClient) AsyncAutoPipelineWithOptions(*goredis.AutoPipelineOptions) (*goredis.AutoPipeliner, error) {
	return c.AutoPipeline()
}
func (*directRedisClient) Subscribe(context.Context, ...string) *goredis.PubSub  { return nil }
func (*directRedisClient) PSubscribe(context.Context, ...string) *goredis.PubSub { return nil }
func (*directRedisClient) SSubscribe(context.Context, ...string) *goredis.PubSub { return nil }

func (c *directRedisClient) checkout(ctx context.Context) (*arrowSearchWire, error) {
	if c.fixed != nil {
		return c.fixed, ctx.Err()
	}
	wire, err := c.pool.acquire(ctx)
	if err != nil {
		return nil, err
	}
	if wire != nil {
		wire.watch(ctx)
		return wire, nil
	}
	opts := *c.cfg.single
	dial := opts.Dialer
	if dial == nil {
		dial = directDialer(opts.TLSConfig, c.timeouts.dial)
	}
	for i := len(c.hooks) - 1; i >= 0; i-- {
		dial = c.hooks[i].DialHook(dial)
	}
	opts.Dialer = dial
	wire, err = dialRedisWire(ctx, &opts, c.cfg.clientVersion, c.timeouts, true)
	if err != nil {
		c.pool.release(nil, false)
	}
	return wire, err
}

func (c *directRedisClient) release(wire *arrowSearchWire, healthy bool) {
	if c.fixed == nil {
		c.pool.release(wire, healthy)
	} else if !healthy {
		_ = wire.Conn.Close()
	}
}

func (c *directRedisClient) Process(ctx context.Context, cmd goredis.Cmder) error {
	next := goredis.ProcessHook(func(ctx context.Context, cmd goredis.Cmder) error {
		return c.exchange(ctx, []goredis.Cmder{cmd}, false)
	})
	for i := len(c.hooks) - 1; i >= 0; i-- {
		next = c.hooks[i].ProcessHook(next)
	}
	err := next(ctx, cmd)
	if err != nil && cmd.Err() == nil {
		cmd.SetErr(err)
	}
	return err
}

func directEncode(args []any) ([]string, error) {
	result := make([]string, len(args))
	for i, v := range args {
		if v == nil {
			continue
		}
		switch v := v.(type) {
		case string:
			result[i] = v
		case []byte:
			result[i] = string(v)
		case bool:
			if v {
				result[i] = "1"
			} else {
				result[i] = "0"
			}
		case time.Duration:
			result[i] = strconv.FormatInt(int64(v), 10)
		case encoding.BinaryMarshaler:
			data, err := v.MarshalBinary()
			if err != nil {
				return nil, err
			}
			result[i] = string(data)
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			result[i] = fmt.Sprint(v)
		default:
			return nil, fmt.Errorf("unsupported Redis argument type %T", v)
		}
	}
	return result, nil
}

func (c *directRedisClient) exchange(ctx context.Context, commands []goredis.Cmder, tx bool) (resultErr error) {
	if len(commands) == 0 {
		return nil
	}
	// Once a response has been consumed, preserve its result if a later
	// request in the same pipeline loses its reply.
	pending := commands
	defer func() {
		if resultErr != nil {
			for _, cmd := range pending {
				cmd.SetErr(resultErr)
			}
		}
	}()
	wire, err := c.checkout(ctx)
	if err != nil {
		return err
	}
	healthy := false
	defer func() { c.release(wire, healthy) }()
	if tx {
		if len(commands) < 2 || commands[0].Name() != "multi" || commands[len(commands)-1].Name() != "exec" {
			return errors.New("invalid Redis transaction frame")
		}
		commands = commands[1 : len(commands)-1]
		pending = commands
	}
	requests := make([][]string, len(commands))
	for i, cmd := range commands {
		if requests[i], err = directEncode(cmd.Args()); err != nil {
			return err
		}
	}
	if tx {
		// Admit MULTI before sending even the first queued write. A refused
		// MULTI must never leave a pipeline of unprotected native mutations.
		if err = wire.expectDirect(ctx, [][]string{{"MULTI"}}, "OK"); err != nil {
			return err
		}
	}
	if err = wire.sendDirect(ctx, requests); err != nil {
		return err
	}
	if tx {
		for range requests {
			if err = wire.expectDirect(ctx, nil, "QUEUED"); err != nil {
				return err
			}
		}
		if err = wire.sendDirect(ctx, [][]string{{"EXEC"}}); err != nil {
			return err
		}
		value, _, err := wire.readDirect(false)
		if err != nil {
			return err
		}
		if value == nil {
			return goredis.TxFailedErr
		}
		if native, ok := value.(directRedisError); ok {
			return native
		}
		values, ok := value.([]any)
		if !ok || len(values) != len(commands) {
			return errors.New("invalid Redis EXEC result")
		}
		for i, cmd := range commands {
			err := setDirectResult(cmd, values[i], nil)
			if resultErr == nil {
				resultErr = err
			}
		}
		pending = nil
		healthy = true
		return resultErr
	}
	for i, cmd := range commands {
		value, raw, err := wire.readDirect(isDirectRaw(cmd))
		if err != nil {
			// Account for a later lost reply even when an earlier reply was
			// a native refusal. The caller must never replay this batch.
			return err
		}
		pending = commands[i+1:]
		if err = setDirectResult(cmd, value, raw); err != nil && resultErr == nil {
			resultErr = err
		}
	}
	healthy = resultErr == nil || resultErr == goredis.Nil || isDirectServerError(resultErr)
	return resultErr
}

func isDirectServerError(err error) bool { _, ok := err.(directRedisError); return ok }

func (w *arrowSearchWire) expectDirect(ctx context.Context, args [][]string, want string) error {
	if len(args) > 0 {
		if err := w.sendDirect(ctx, args); err != nil {
			return err
		}
	}
	reply, _, err := w.readDirect(false)
	if err != nil {
		return err
	}
	if native, ok := reply.(directRedisError); ok {
		return native
	}
	if reply != want {
		return fmt.Errorf("Redis transaction did not return %s", want)
	}
	return nil
}

type directPipeline struct {
	directCommandSet
	client *directRedisClient
	queue  []goredis.Cmder
	tx     bool
}

func (c *directRedisClient) pipeline(tx bool) *directPipeline {
	p := &directPipeline{client: c, tx: tx}
	p.directCommandSet.process = p.Process
	return p
}

func (c *directRedisClient) Pipeline() goredis.Pipeliner   { return c.pipeline(false) }
func (c *directRedisClient) TxPipeline() goredis.Pipeliner { return c.pipeline(true) }
func (c *directRedisClient) Pipelined(ctx context.Context, fn func(goredis.Pipeliner) error) ([]goredis.Cmder, error) {
	return c.pipeline(false).Pipelined(ctx, fn)
}
func (c *directRedisClient) TxPipelined(ctx context.Context, fn func(goredis.Pipeliner) error) ([]goredis.Cmder, error) {
	return c.pipeline(true).Pipelined(ctx, fn)
}
func (p *directPipeline) Process(_ context.Context, cmd goredis.Cmder) error {
	p.queue = append(p.queue, cmd)
	return nil
}
func (p *directPipeline) BatchProcess(_ context.Context, cmds ...goredis.Cmder) error {
	p.queue = append(p.queue, cmds...)
	return nil
}
func (p *directPipeline) Cmds() []goredis.Cmder         { return p.queue }
func (p *directPipeline) Len() int                      { return len(p.queue) }
func (p *directPipeline) Discard()                      { p.queue = nil }
func (p *directPipeline) Pipeline() goredis.Pipeliner   { return p }
func (p *directPipeline) TxPipeline() goredis.Pipeliner { return p.client.pipeline(true) }
func (p *directPipeline) Pipelined(ctx context.Context, fn func(goredis.Pipeliner) error) ([]goredis.Cmder, error) {
	if err := fn(p); err != nil {
		return nil, err
	}
	return p.Exec(ctx)
}
func (p *directPipeline) TxPipelined(ctx context.Context, fn func(goredis.Pipeliner) error) ([]goredis.Cmder, error) {
	return p.client.TxPipelined(ctx, fn)
}
func (p *directPipeline) Exec(ctx context.Context) ([]goredis.Cmder, error) {
	cmds := p.queue
	p.queue = nil
	if len(cmds) == 0 {
		return nil, nil
	}
	send := cmds
	if p.tx {
		send = append([]goredis.Cmder{goredis.NewStatusCmd(ctx, "multi")}, cmds...)
		send = append(send, goredis.NewSliceCmd(ctx, "exec"))
	}
	next := goredis.ProcessPipelineHook(func(ctx context.Context, commands []goredis.Cmder) error {
		return p.client.exchange(ctx, commands, p.tx)
	})
	for i := len(p.client.hooks) - 1; i >= 0; i-- {
		next = p.client.hooks[i].ProcessPipelineHook(next)
	}
	return cmds, next(ctx, send)
}

type redisWatchTx interface {
	setScanner
	Get(context.Context, string) *goredis.StringCmd
	HGet(context.Context, string, string) *goredis.StringCmd
	HExists(context.Context, string, string) *goredis.BoolCmd
	SIsMember(context.Context, string, any) *goredis.BoolCmd
	Exists(context.Context, ...string) *goredis.IntCmd
	Pipelined(context.Context, func(goredis.Pipeliner) error) ([]goredis.Cmder, error)
	TxPipelined(context.Context, func(goredis.Pipeliner) error) ([]goredis.Cmder, error)
}

func (c *directRedisClient) Watch(context.Context, func(*goredis.Tx) error, ...string) error {
	return errors.New("direct WATCH requires the store transaction interface")
}

func watchRedis(ctx context.Context, client goredis.UniversalClient, fn func(redisWatchTx) error, keys ...string) error {
	if c, ok := client.(*directRedisClient); ok {
		wire, err := c.checkout(ctx)
		if err != nil {
			return err
		}
		// Closing the leased socket releases WATCH even after a callback
		// error, cancellation, or an uncertain EXEC. Never lend it again.
		defer c.release(wire, false)
		child := newDirectRedisClient(c.cfg, c.timeouts)
		child.fixed, child.hooks = wire, c.hooks
		if err = child.Do(ctx, appendRedisStrings([]any{"watch"}, keys)...).Err(); err != nil {
			return err
		}
		return fn(child)
	}
	return client.Watch(ctx, func(tx *goredis.Tx) error { return fn(tx) }, keys...)
}

// Used by execution pool dial hooks. The socket returned by this dialer
// already has TLS applied when configured.
func directDialer(tlsConfig *tls.Config, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network == "" {
			network = "tcp"
		}
		if tlsConfig == nil {
			return dialDirectSocket(ctx, network, address, timeout)
		}
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: timeout}, Config: tlsConfig}
		return d.DialContext(ctx, network, address)
	}
}
