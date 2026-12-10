// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Fencing live creation on one new prefix (#761).
//
// SQL CREATE TABLE (… AS SELECT) and Arrow create/create_append check that
// their prefix is empty, then reserve a building registration, create its
// index and publish it. Two creators that both passed the checks before either
// reserved would both succeed, each table showing the other's rows. So the
// reservation also claims the prefix in liveCreationClaims, in the metadata
// slot, in the same function call that writes the building record:
//
//   - A reservation is refused (55006) while an unexpired claim overlaps its
//     prefix (equal, or one is a prefix of the other). It writes nothing.
//   - After reserving, creation checks that no other live table's index covers
//     or sits inside its prefix. A creator that claimed only after another one
//     published finds that creator's index here, and withdraws its reservation
//     and claim before it creates anything.
//   - Publication requires the claim to still carry this creation's token
//     (its index name) and removes it in the same function call.
//   - A claim expires liveCreationLease after it was made. Only a reservation
//     on an overlapping prefix, or one that finds the claim table full, removes
//     an expired claim. If that happened to a slow creator, its publication is
//     refused (40001) and its building registration and index remain for DROP
//     TABLE or live unregister.
//
// So of two creations on overlapping prefixes at most one publishes. Live
// registration of an existing collection takes no claim: it does not require an
// empty prefix.
const (
	liveCreationClaims    = livePrefix + "creating"
	liveCreationLease     = 10 * time.Minute
	liveCreationMaxClaims = 1024
	stateObjectInUse      = "55006" // object_in_use
)

// KEYS: registry, claims, the schema's DROP SCHEMA tombstone (the claims key
// again for redis_live, with ARGV[7] '0').
// ARGV: table name, building record, max tables, prefix, token, lease ms,
// check tombstone, max claims. A claim is "<expiry ms> <token>".
const liveCreateReserveLua = `
if ARGV[7] == '1' and redis.call('EXISTS',KEYS[3]) == 1 then return -2 end
if redis.call('HEXISTS',KEYS[1],ARGV[1]) == 1 then return 0 end
if redis.call('HLEN',KEYS[1]) >= tonumber(ARGV[3]) then return -1 end
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local prefix = ARGV[4]
local full = redis.call('HLEN',KEYS[2]) >= tonumber(ARGV[8])
local claims = redis.call('HGETALL',KEYS[2])
for i = 1, #claims, 2 do
  local p = claims[i]
  local expiry = tonumber(string.match(claims[i + 1], '^%d+'))
  local overlap = string.sub(p, 1, #prefix) == prefix or string.sub(prefix, 1, #p) == p
  if expiry ~= nil and expiry > now then
    if overlap then return -3 end
  elseif overlap or full then
    redis.call('HDEL',KEYS[2],p)
  end
end
if redis.call('HLEN',KEYS[2]) >= tonumber(ARGV[8]) then return -4 end
redis.call('HSET',KEYS[2],prefix,string.format('%d %s', now + tonumber(ARGV[6]), ARGV[5]))
redis.call('HSET',KEYS[1],ARGV[1],ARGV[2])
return 1`

// KEYS: registry, claims. ARGV: table name, building record, ready record,
// prefix, token.
const liveCreatePublishLua = `
if redis.call('HGET',KEYS[1],ARGV[1]) ~= ARGV[2] then return 0 end
local claim = redis.call('HGET',KEYS[2],ARGV[4])
if not claim or string.match(claim, '^%d+ (.*)$') ~= ARGV[5] then return -1 end
redis.call('HSET',KEYS[1],ARGV[1],ARGV[3])
redis.call('HDEL',KEYS[2],ARGV[4])
return 1`

// KEYS: registry, claims. ARGV: table name, building record, prefix, token.
// Each is removed only if it is still this creation's.
const liveCreateWithdrawLua = `
local n = 0
if redis.call('HGET',KEYS[1],ARGV[1]) == ARGV[2] then redis.call('HDEL',KEYS[1],ARGV[1]); n = 1 end
local claim = redis.call('HGET',KEYS[2],ARGV[3])
if claim and string.match(claim, '^%d+ (.*)$') == ARGV[4] then redis.call('HDEL',KEYS[2],ARGV[3]) end
return n`

// reserveLiveCreation is reserveLive for a new collection: the building
// record and the prefix claim are written together, or neither.
func (s *store) reserveLiveCreation(ctx context.Context, meta *tableMeta) (string, error) {
	raw, err := marshalLiveRecord(liveRecord{State: "building", Meta: meta})
	if err != nil {
		return "", err
	}
	if len(raw) > 1<<20 {
		return "", errorf(adbc.StatusInvalidArgument, "live descriptor exceeds 1 MiB")
	}
	ref := liveRefOf(meta)
	tombstone, check := liveCreationClaims, "0"
	if ref.id != "" {
		tombstone, check = ref.stateKey(), "1"
	}
	n, err := once(ctx, s.client, "FCALL", redisFunctionName(liveCreateReserveLua), 3, ref.registry(), liveCreationClaims, tombstone,
		meta.Name, string(raw), liveMaxTables, meta.prefix(), meta.index(), liveCreationLease.Milliseconds(), check, liveCreationMaxClaims).Int()
	if liveFCALLRefused(err) {
		return "", liveRefused(err, "live registration refused by Redis ACL before it ran; no registration or prefix claim was written")
	}
	if err != nil {
		return "", wrapRedis(err, "live registration outcome uncertain; inspect before retrying")
	}
	switch n {
	case 1:
	case -2:
		return "", errorf(adbc.StatusInvalidState, "live schema %q is being dropped", meta.Schema)
	case -3:
		return "", stateErrorf(stateObjectInUse, "another live table creation claims a prefix overlapping %q; retry after it finishes (an abandoned claim expires after %s)", meta.prefix(), liveCreationLease)
	case -4:
		return "", stateErrorf(stateObjectInUse, "%d live table creations are in progress; retry after one finishes", liveCreationMaxClaims)
	default:
		return "", errorf(adbc.StatusAlreadyExists, "live table already registered or capacity reached")
	}
	if err := s.confirmLiveReservation(ctx, meta, string(raw)); err != nil {
		return "", err
	}
	return string(raw), nil
}

// withdrawLiveCreation removes a reservation, and its claim, that has created
// nothing yet.
func (s *store) withdrawLiveCreation(ctx context.Context, meta *tableMeta, raw string) error {
	_, err := once(ctx, s.client, "FCALL", redisFunctionName(liveCreateWithdrawLua), 2, liveRefOf(meta).registry(), liveCreationClaims,
		meta.Name, raw, meta.prefix(), meta.index()).Int()
	if err != nil {
		return wrapRedis(err, "live reservation withdrawal outcome is uncertain; the registration may remain building (DROP TABLE or live unregister removes it)")
	}
	return nil
}

// publishLiveCreation is publishLive for a new collection: it also requires
// and removes this creation's prefix claim.
func (s *store) publishLiveCreation(ctx context.Context, meta *tableMeta, before string) error {
	if err := s.validateLiveIndex(ctx, meta); err != nil {
		return err
	}
	after, err := marshalLiveRecord(liveRecord{State: "ready", Meta: meta})
	if err != nil {
		return err
	}
	n, err := once(ctx, s.client, "FCALL", redisFunctionName(liveCreatePublishLua), 2, liveRefOf(meta).registry(), liveCreationClaims,
		meta.Name, before, string(after), meta.prefix(), meta.index()).Int()
	if err != nil {
		return wrapRedis(err, "live registration publication outcome is uncertain")
	}
	switch n {
	case 1:
		return nil
	case -1:
		return stateErrorf("40001", "the claim on live prefix %q expired and was taken by another creation; the building registration and its index remain (DROP TABLE or live unregister removes them)", meta.prefix())
	}
	return errorf(adbc.StatusInvalidState, "live registration changed during publication")
}

// requireNoOtherLiveIndex refuses a creation whose prefix another live
// table's index covers or sits inside. It runs after the reservation, so it
// sees the index of any creation that published before this one claimed.
func (s *store) requireNoOtherLiveIndex(ctx context.Context, meta *tableMeta) error {
	reply, err := s.searchDo(ctx, "", "FT._LIST").Result()
	if err != nil {
		return wrapRedis(err, "FT._LIST failed")
	}
	names, _ := reply.([]any)
	for _, n := range names {
		name, _ := n.(string)
		if !strings.HasPrefix(name, liveIndexPrefix) || name == meta.index() {
			continue
		}
		info, err := s.searchDo(ctx, name, "FT.INFO", name).Result()
		if err != nil {
			if isUnknownIndex(err) {
				continue
			}
			return wrapRedis(err, "cannot verify that no other live table covers prefix "+meta.prefix())
		}
		for _, p := range indexInfoOf(info).prefixes {
			if prefixesOverlap(p, meta.prefix()) {
				return errorf(adbc.StatusInvalidState, "live table index %q already covers prefix %q; choose another prefix", name, meta.prefix())
			}
		}
	}
	return nil
}
