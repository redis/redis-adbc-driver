// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"math"
	"slices"
	"strconv"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// flexInkeysHashBytes is the existing write-side guard for unmanaged HASHes.
// Search on Flex can miss writes near or beyond this size in FT.SEARCH INKEYS
// (MOD-21916). Size alone cannot prove membership or non-membership.
const flexInkeysHashBytes = 8 << 20

// flexHashBytes bounds a HASH's serialized size from above: its field names and
// values, plus 24 bytes per field and 32 per HASH. Length prefixes (at most 5
// bytes for each name and each value) and TTL metadata (8 bytes, and at most 9
// per field) fit within those allowances.
func flexHashBytes(fields, bytes int) int { return 32 + 24*fields + bytes }

// Keep repeated per-page proofs small for retained partition and import reads.
const flexInkeysProofLimit = 4096

func (s *store) resolveFlexInkeysMisses(ctx context.Context, node searchConn, meta *tableMeta, members, misses []string, explicitKeys bool, inventory *[]string) ([]string, error) {
	index := meta.index()
	var unresolved []string
	for len(misses) > 0 {
		end, err := flexUnmanagedBatchLen(index, misses)
		if err != nil {
			return nil, err
		}
		possible, err := s.flexInkeysPossibleHashes(ctx, misses[:end])
		if err != nil {
			return nil, err
		}
		unresolved = append(unresolved, possible...)
		misses = misses[end:]
	}
	if len(unresolved) == 0 {
		return members, nil
	}
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	expected, err := s.countMatches(ctx, index, "*")
	if err != nil {
		return nil, err
	}
	useInventory := inventory != nil && expected >= flexInkeysProofLimit
	if expected < 0 || expected == math.MaxInt64 {
		return nil, errorf(adbc.StatusIO, "invalid Flex INKEYS membership count %d for application index %q", expected, index)
	}
	if !explicitKeys && !useInventory && expected >= flexInkeysProofLimit {
		return nil, errorf(adbc.StatusNotImplemented, "cannot verify Flex INKEYS miss for %.256q: application index %q must return fewer than %d keys", unresolved[0], index, flexInkeysProofLimit)
	}
	// Deliberately omit INKEYS and do not infer membership from source HASHes.
	// Search applies the application index's own FILTER and prefix rules.
	// Request one extra result to prove completeness without relying on an
	// ordering across pages. Search enforces its configured result limit.
	count, keys, err := flexInkeysSearchKeys(ctx, node, index, "*", expected+1)
	if err != nil {
		cap, refused := searchLimitRefusal(err)
		if !refused || cap <= 0 || cap > expected || (!explicitKeys && inventory == nil) {
			return nil, wrapRedis(err, "Flex INKEYS membership fallback failed")
		}
		if expected > cap {
			return s.flexInkeysAboveSearchCap(ctx, node, meta, members, unresolved, cap)
		}
		// The application index fits exactly. An independent count and a
		// warning-free reply containing exactly that many keys prove membership.
		count, keys, err = flexInkeysSearchKeys(ctx, node, index, "*", cap)
		if err != nil {
			return nil, wrapRedis(err, "Flex INKEYS membership fallback failed")
		}
	}
	if count != expected || count != int64(len(keys)) {
		return nil, errorf(adbc.StatusIO, "cannot verify Flex INKEYS miss for %.256q: application index %q did not return the expected complete key list", unresolved[0], index)
	}
	if useInventory {
		*inventory = keys
		return nil, nil
	}
	indexed := make(map[string]bool, len(unresolved))
	for _, key := range unresolved {
		indexed[key] = false
	}
	for _, key := range keys {
		// Search can retain two documents for one HASH after a large write.
		// The counts above account for documents. SQL membership is per key.
		if _, requested := indexed[key]; requested {
			indexed[key] = true
		}
	}
	for _, key := range unresolved {
		if indexed[key] {
			members = append(members, key)
		}
	}
	return members, nil
}

func flexInkeysSearchKeys(ctx context.Context, node searchConn, index, query string, limit int64) (int64, []string, error) {
	reply, err := node.Do(ctx, "FT.SEARCH", index, query, "NOCONTENT", "LIMIT", 0, limit, "TIMEOUT", 0, "DIALECT", 2).Result()
	if err != nil {
		return 0, nil, err
	}
	if snapshotReplyWarning(reply) {
		return 0, nil, errorf(adbc.StatusIO, "Flex INKEYS membership fallback returned a partial-result warning")
	}
	count, keys, err := parseBoundedSearch(reply)
	if err != nil {
		return 0, nil, err
	}
	if count < int64(len(keys)) || int64(len(keys)) > limit || slices.Contains(keys, "") {
		return 0, nil, errorf(adbc.StatusIO, "invalid key list in Flex INKEYS membership fallback")
	}
	return count, keys, nil
}

// Above the result cap, a Search hit still proves membership. A capped reply
// or a query based on a live HASH value cannot prove that a key is absent.
func (s *store) flexInkeysAboveSearchCap(ctx context.Context, node searchConn, meta *tableMeta, members, unresolved []string, cap int64) ([]string, error) {
	index := meta.index()
	_, keys, err := flexInkeysSearchKeys(ctx, node, index, "*", min(cap, flexInkeysProofLimit))
	if err != nil {
		return nil, wrapRedis(err, "Flex INKEYS membership fallback failed")
	}
	var field string
	for _, col := range meta.Columns {
		if col.Indexed && col.Type.Kind.isInteger() && simpleName(col.field()) {
			field = col.field()
			break
		}
	}
	for _, key := range unresolved {
		if !slices.Contains(keys, key) {
			found, err := s.flexInkeysNumericHit(ctx, node, index, key, field, min(cap, flexUnmanagedBatchRows))
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, errorf(adbc.StatusNotImplemented, "cannot verify Flex INKEYS miss for %.256q: application index %q exceeds Search's %d-result limit", key, index, cap)
			}
		}
		members = append(members, key)
	}
	return members, nil
}

func (s *store) flexInkeysNumericHit(ctx context.Context, node searchConn, index, key, field string, limit int64) (bool, error) {
	if field == "" {
		return false, nil
	}
	value, err := s.redis(ctx).HGet(ctx, key, field).Result()
	if err == goredis.Nil || isWrongType(err) {
		return false, nil
	}
	if err != nil {
		return false, wrapRedis(err, "could not read Flex INKEYS numeric search hint")
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return false, nil
	}
	literal := strconv.FormatInt(n, 10)
	query := "@" + field + ":[" + literal + " " + literal + "]"
	_, keys, err := flexInkeysSearchKeys(ctx, node, index, query, limit)
	if err != nil {
		return false, wrapRedis(err, "Flex INKEYS numeric membership search failed")
	}
	return slices.Contains(keys, key), nil
}

func (s *store) flexInkeysPossibleHashes(ctx context.Context, misses []string) ([]string, error) {
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	pipe := s.redis(ctx).Pipeline()
	types := make([]*goredis.Cmd, len(misses))
	for i, key := range misses {
		cmd := goredis.NewCmd(ctx, "TYPE", key)
		cmd.SetFirstKeyPos(1)
		if err := pipe.Process(ctx, onceCmd{cmd}); err != nil {
			return nil, wrapRedis(err, "Flex INKEYS source type check failed")
		}
		types[i] = cmd
	}
	_, execErr := pipe.Exec(ctx)
	accounted := execErr == nil
	var possible []string
	for i, cmd := range types {
		kind, err := cmd.Text()
		if nativeCommandPermission(err, "type") {
			// TYPE only skips the match-all proof for keys that cannot be
			// rows. Search still proves membership and HASH reads apply ACLs.
			accounted = accounted || sameNativeRedisError(execErr, err)
			possible = append(possible, misses[i])
			continue
		}
		if err != nil {
			return nil, wrapRedis(err, "Flex INKEYS source type check failed")
		}
		if kind == "" {
			return nil, errorf(adbc.StatusIO, "empty Flex INKEYS source type reply")
		}
		if kind == "hash" {
			possible = append(possible, misses[i])
		}
	}
	if !accounted {
		return nil, wrapRedis(execErr, "Flex INKEYS source type check failed")
	}
	return possible, nil
}

// flexKeyRowSizeLua refuses a keyRowUpdateLua change (same KEYS and ARGV, with
// n already read) that would grow KEYS[1]'s flexHashBytes bound to
// flexInkeysHashBytes or more: -2. A change that doesn't grow the bound can't
// take a HASH over the limit, and is allowed without measuring. Otherwise the
// unchanged fields are measured without fetching values, within a budget of
// 8,192 units (one per HSCAN page and per field); a HASH too wide to measure
// within it is refused too: -3. The literals are flexInkeysHashBytes and
// flexKeyRowSizeBudget. Fields that HSCAN repeats only raise the bound, and a
// field both set and deleted ends up deleted, as in keyRowUpdateApply.
const flexKeyRowSizeLua = `local changed, grow, bytes = {}, 0, 32
for i = 2 + 2 * n, #ARGV do changed[ARGV[i]] = false end
for i = 2, 2 * n, 2 do
  if changed[ARGV[i]] ~= false then changed[ARGV[i]] = ARGV[i + 1] end
end
local kept = redis.call('HLEN', KEYS[1])
for field, value in pairs(changed) do
  if redis.call('HEXISTS', KEYS[1], field) == 1 then
    kept = kept - 1
    grow = grow - 24 - #field - redis.call('HSTRLEN', KEYS[1], field)
  end
  if value then
    bytes = bytes + 24 + #field + #value
    grow = grow + 24 + #field + #value
  end
end
if grow > 0 then
  bytes = bytes + 24 * kept
  local cursor, budget = '0', 8192
  while bytes < 8388608 do
    if budget <= 0 then return -3 end
    local page = redis.call('HSCAN', KEYS[1], cursor, 'COUNT', 128, 'NOVALUES')
    cursor = page[1]
    budget = budget - 1 - #page[2]
    for _, field in ipairs(page[2]) do
      if changed[field] == nil then bytes = bytes + #field + redis.call('HSTRLEN', KEYS[1], field) end
    end
    if cursor == '0' then break end
  end
  if bytes >= 8388608 then return -2 end
end
`

// flexKeyRowSizeBudget is the work budget for the single-function size check.
// A wider HASH falls back to paged measurement under WATCH.
const flexKeyRowSizeBudget = 8192

// flexKeyRowUpdateLua is keyRowUpdateLua with flexKeyRowSizeLua's refusals.
// Flex unmanaged UPDATE writes each row with it: Search on Flex INKEYS could
// miss a HASH that the write took to 8 MiB or more, and Flex reads would then
// fail on it (#796).
const flexKeyRowUpdateLua = keyRowUpdateHead + flexKeyRowSizeLua + keyRowUpdateApply

var flexKeyRowUpdateScript = newRedisFunction(flexKeyRowUpdateLua)

// flexKeyRowCheckLua runs flexKeyRowSizeLua without writing: 1 when the change
// is allowed, and 0 when KEYS[1] isn't a HASH, which the update itself handles.
const flexKeyRowCheckLua = `
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then return 0 end
local n = tonumber(ARGV[1])
` + flexKeyRowSizeLua + `return 1
`

var flexKeyRowCheckScript = newReadOnlyRedisFunction(flexKeyRowCheckLua)

// checkFlexKeyRowSizes refuses, before anything is written, an unmanaged
// UPDATE that would grow a source HASH to flexInkeysHashBytes or more.
// flexKeyRowUpdateScript checks each row again when it writes it. Only direct
// replies allow a change.
func (s *store) checkFlexKeyRowSizes(ctx context.Context, changes []rowChange) error {
	for start := 0; start < len(changes); start += pipelineChunk {
		chunk := changes[start:min(start+pipelineChunk, len(changes))]
		pipe := s.redis(ctx).Pipeline()
		commands := make([]*goredis.Cmd, len(chunk))
		for i, ch := range chunk {
			args := append(flexKeyRowCheckScript.Args(1), ch.key)
			commands[i] = goredis.NewCmd(ctx, append(args, keyRowArgs(ch)...)...)
			_ = pipe.Process(ctx, onceCmd{commands[i]})
		}
		_, execErr := pipe.Exec(ctx)
		for i, command := range commands {
			reply, err := command.Result()
			if err != nil {
				return wrapRedis(err, "Flex unmanaged UPDATE size check failed")
			}
			n, ok := reply.(int64)
			if ok && n == -3 {
				n, err = s.checkOrUpdateFlexWideHash(ctx, chunk[i], false)
				if err != nil {
					return wrapRedis(err, "Flex unmanaged UPDATE size check failed")
				}
			}
			if !ok || n != 0 && n != 1 {
				return flexKeyRowSizeError(chunk[i].key, n, false)
			}
		}
		if execErr != nil {
			return wrapRedis(execErr, "Flex unmanaged UPDATE size check failed")
		}
	}
	return nil
}

// flexKeyRowSizeError is the error for a flexKeyRowSizeLua refusal or an
// unexpected reply. written says that earlier rows of the UPDATE may already
// have been changed.
func flexKeyRowSizeError(key string, code int64, written bool) error {
	suffix := ""
	if written {
		suffix = "; earlier row changes may have applied"
	}
	switch code {
	case -2:
		return errorf(adbc.StatusInvalidArgument, "unmanaged UPDATE would grow HASH %.256q to 8 MiB or more; Search on Flex FT.SEARCH INKEYS can miss such HASHes, so Flex reads could not return it%s", key, suffix)
	case -3:
		return errorf(adbc.StatusNotImplemented, "Flex mode cannot check whether unmanaged UPDATE would grow HASH %.256q to 8 MiB within the paged measurement budget%s", key, suffix)
	}
	return errorf(adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply%s", suffix)
}
