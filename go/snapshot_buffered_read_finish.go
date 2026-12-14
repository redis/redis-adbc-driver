// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

const snapshotBufferedReadFinishBody = `
local k = KEYS[1]
local t = redis.call('TIME')
local now = tonumber(t[1])*1000 + math.floor(tonumber(t[2])/1000)
if redis.call('HGET', k, 'format') ~= '17' then return redis.error_reply('missing or unsupported snapshot catalog') end
local field = 'p:'..ARGV[1]
local raw = redis.call('HGET', k, field)
if not raw then return 0 end
local pin = cjson.decode(raw)
if pin.root ~= ARGV[2] or pin.expires <= now or pin.writing ~= false or pin.partition then return 0 end
local released = redis.pcall('HDEL', k, field)
if type(released) == 'table' and released.err then return 2 end
if released ~= 1 then return redis.error_reply('unexpected snapshot release result') end
return 1
`

// Keep the optional function outside the required Functions manifest. An
// existing driver user may have permission to execute the installed standard
// library without permission to install a new one.
var snapshotBufferedReadFinishLibrary, snapshotBufferedReadFinishCode, snapshotBufferedReadFinishFunction, snapshotBufferedReadFinishProbe = buildSnapshotBufferedReadFinishLibrary()

func buildSnapshotBufferedReadFinishLibrary() (library, code, function, probe string) {
	const probeBody = "return 1"
	version := sha256.Sum256([]byte(snapshotBufferedReadFinishBody + "\n" + probeBody + redisReadOnlyFunctionFlags))
	library = fmt.Sprintf("adbc_buffered_read_%x", version)
	function, probe = library+"_finish", library+"_probe"
	code = fmt.Sprintf("#!lua name=%s\nredis.register_function('%s',function(KEYS,ARGV)\n%s\nend)\nredis.register_function{function_name='%s',callback=function(KEYS,ARGV) %s end,flags=%s}\n",
		library, function, snapshotBufferedReadFinishBody, probe, probeBody, redisReadOnlyFunctionFlags)
	return
}

func snapshotBufferedReadFinishEnabled() bool {
	return os.Getenv("REDIS_ARROW_FUSE_BUFFERED_READ_FINISH") == "1"
}

func installSnapshotBufferedReadFinish(ctx context.Context, client processor) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := func() (any, error) {
		return once(ctx, client, "FCALL_RO", snapshotBufferedReadFinishProbe, 0).Result()
	}
	value, err := probe()
	if err == nil {
		return value == int64(1)
	}
	if ctx.Err() != nil || !snapshotNativeRefusal(err, "Function not found") {
		return false
	}
	err = once(ctx, client, "FUNCTION", "LOAD", snapshotBufferedReadFinishCode).Err()
	if ctx.Err() != nil || (err != nil && !snapshotNativeRefusal(err, "Library '"+snapshotBufferedReadFinishLibrary+"' already exists")) {
		return false
	}
	value, err = probe()
	return err == nil && value == int64(1)
}

type snapshotBufferedReadFinish struct {
	ctx context.Context
	err error // written by the heartbeat before done is closed
}

func (p *snapshotPin) tryFinishBufferedRead(ctx context.Context, stmt Stmt, result execResult, write bool) (used bool, err error) {
	if p == nil || write || !p.ordinaryRead || p.reader || p.shared != nil || p.writerTurn != nil ||
		p.store.restrictedReader || !p.store.bufferedReadFinish || !snapshotBufferedReadFinishEnabled() ||
		!result.isQuery || result.stream != nil {
		return false, nil
	}
	if _, ok := stmt.(*SelectStmt); !ok {
		return false, nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin != p || scope.store != p.store || scope.id != p.root ||
		scope.write || scope.operation || scope.partition || scope.maintenance {
		return false, nil
	}
	p.mu.Lock()
	ordinary := p.workspace == "" && !p.materialized
	p.mu.Unlock()
	if !ordinary || ctx.Err() != nil {
		return false, nil
	}
	p.releaseMu.Lock()
	if p.stopping || p.renewing {
		p.releaseMu.Unlock()
		return false, nil
	}
	request := &snapshotBufferedReadFinish{ctx: ctx}
	p.readFinish = request
	p.stopHeartbeatLocked()
	p.releaseMu.Unlock()
	<-p.done
	return true, request.err
}

func (p *snapshotPin) stopHeartbeatLocked() {
	if !p.stopping {
		p.stopping = true
		close(p.stop)
	}
}

func (p *snapshotPin) finishHeartbeat() {
	p.releaseMu.Lock()
	p.stopHeartbeatLocked()
	request := p.readFinish
	p.readFinish = nil
	p.releaseMu.Unlock()
	if request != nil {
		proved, releaseErr := p.completeBufferedRead(request)
		if proved {
			p.releaseMu.Lock()
			p.releaseErr = releaseErr
			p.releaseMu.Unlock()
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.control(ctx, "release", "").Err()
	p.releaseMu.Lock()
	p.releaseErr = err
	p.releaseMu.Unlock()
}

func (p *snapshotPin) completeBufferedRead(request *snapshotBufferedReadFinish) (proved bool, releaseErr error) {
	ctx := request.ctx
	if request.err = p.validLocal(ctx); request.err != nil {
		return false, nil
	}
	// Use the same native command and declared keys as the legacy valid and
	// release FCALLs. Every inner command still uses the caller's ACLs.
	value, err := once(ctx, p.store.client, snapshotBufferedReadFinishArgs(p.token, p.root)...).Result()
	if snapshotNativeRefusal(err, "Function not found") {
		// A direct pre-execution refusal proves the function did not run.
		// A timeout or lost reply must never be retried or treated as valid.
		request.err = p.valid(ctx)
		return false, nil
	}
	if err != nil {
		request.err = wrapRedis(transportContextError(ctx, err), "failed to validate statement snapshot")
		return false, nil
	}
	switch value {
	case int64(0):
		request.err = p.validStatus(ctx, 0)
		return false, nil
	case int64(1):
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.snapshotBufferedReadFinishes.Add(1)
		}
		return true, nil
	case int64(2):
		// The server proved the lease but could not delete the token.
		// Defer the original bounded best-effort cleanup to release().
		return true, errors.New("buffered read snapshot cleanup refused")
	default:
		request.err = errorf(adbc.StatusIO, "invalid buffered read snapshot acknowledgement")
		return false, nil
	}
}

func snapshotBufferedReadFinishArgs(token, root string) []any {
	args := []any{"FCALL", snapshotBufferedReadFinishFunction, 1 + len(snapshotControlGraphKeys), snapshotCatalogKey}
	args = append(args, snapshotControlGraphKeys[:]...)
	return append(args, token, root)
}
