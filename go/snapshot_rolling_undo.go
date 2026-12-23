// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// OptionStringUndoHandle returns the undo handle produced by an ordinary
// managed write on this statement.
const OptionStringUndoHandle = "adbc.redis.undo_handle"

// One extra native-value reference per table keeps the preimage and its data
// alive without retaining the catalog generation or counting against pin limits.
const snapshotRollingUndoLua = `
local function plan_rolling_undo(graph,op,id,expected,nextmap,updates)
 local output={}
 local function owner(map,key,slot)
  local bucket=redis.call('HGET',map,slot)
  if bucket then return redis.call('HGET','` + snapshotPrefix + `metadata:bucket:'..bucket..':'..slot,key) end
 end
 local function native(owner,key) return '` + snapshotPrefix + `workspace:'..owner..':'..key end
 local function require_value(key)
  if tonumber(redis.call('HGET',graph,'v:'..key) or '0')<=0 or redis.call('HGET',graph,'e:'..key)~='1' then
   error('missing managed undo metadata reference')
  end
 end
 for _,update in ipairs(updates) do
  local field='u:'..update.key
  local old=redis.call('HGET',graph,field)
  if old or update.undo then
   local saved=old and cjson.decode(old)
   if saved and (not reader_hex(saved.source,32) or not reader_hex(saved.version,32) or not reader_hex(saved.commit,32) or
       (saved.group and (type(saved.group)~="number" or saved.group<2 or saved.group%1~=0))) then
    error('invalid managed undo metadata')
   end
   local change={field=field}
   local keep_source=false
   if op=='publish_compaction' or update.undo then
    -- The low byte of FNV-1a, matching snapshotMetadataSlot.
    local hash=197
    for i=1,#update.key do hash=(bit.bxor(hash,string.byte(update.key,i))*147)%256 end
    local slot=string.format('%02x',hash)
    local previous=owner('` + snapshotPrefix + `metadata:root:'..expected,update.key,slot)
    local version=owner(nextmap,update.key,slot)
    if op=='publish_compaction' and saved and previous==saved.version then
     if not version then error('missing compacted managed undo descriptor') end
     saved.version=version
     change.value=cjson.encode(saved)
     keep_source=true
    elseif op=='publish' and update.undo then
     if not previous or not version then error('missing managed undo descriptor at publication') end
     change.retain=native(previous,update.key)
     require_value(change.retain)
     change.value=cjson.encode({source=previous,version=version,commit=id,group=update.undo_group})
    end
   end
   -- Compaction moves the fence in place.
   if saved and not keep_source then
    change.release=native(saved.source,update.key)
    require_value(change.release)
   end
   if (change.value and not redis.acl_check_cmd('HSET',graph,field,change.value)) or
      (not change.value and not redis.acl_check_cmd('HDEL',graph,field)) or
      (change.retain and not redis.acl_check_cmd('HINCRBY',graph,'v:'..change.retain,1)) or
      (change.release and (not redis.acl_check_cmd('HINCRBY',graph,'v:'..change.release,-1) or
       not redis.acl_check_cmd('ZADD','` + snapshotMetadataValueQueue + `',0,change.release))) then
    error('NOPERM managed undo metadata publication')
   end
   table.insert(output,change)
  end
 end
 return output
end

local function apply_rolling_undo(graph,updates)
 for _,change in ipairs(updates) do
  if change.retain then redis.call('HINCRBY',graph,'v:'..change.retain,1) end
  if change.value then redis.call('HSET',graph,change.field,change.value)
  else redis.call('HDEL',graph,change.field) end
  if change.release and redis.call('HINCRBY',graph,'v:'..change.release,-1)==0 then
   redis.call('ZADD','` + snapshotMetadataValueQueue + `',0,change.release)
  end
 end
end
`

type rollingUndoHandleKey struct{}

type rollingUndoRecord struct {
	Source  string `json:"source"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Group   int    `json:"group,omitempty"`
}

func markRollingUndo(ctx context.Context, target *tableMeta) {
	if !snapshotUndoEligible(target) {
		return
	}
	scope := snapshotOf(ctx)
	table := strings.TrimPrefix(metaKey(target.Schema, target.Name), metaPrefix)
	sequence := strings.TrimPrefix(seqKey(target.Schema, target.Name), metaPrefix)
	scope.metadataMu.Lock()
	defer scope.metadataMu.Unlock()
	for key := range scope.metadata.changed {
		if key != table && key != sequence {
			return
		}
	}
	if scope.metadata.dirty[table] {
		scope.undoTarget = table
	}
}

func recordRollingUndoHandle(ctx context.Context, sess *session) string {
	handle := rollingUndoHandle(snapshotOf(ctx))
	if handle == "" {
		return ""
	}
	if destination, _ := ctx.Value(rollingUndoHandleKey{}).(*string); destination != nil {
		*destination = handle
	}
	if sess != nil {
		sess.lastUndoHandle.Store(&handle)
	}
	return handle
}

const groupUndoPrefix = "undo-block:"

func isGroupUndoHandle(handle string) bool {
	return strings.HasPrefix(handle, groupUndoPrefix)
}

func rollingUndoHandle(scope *snapshotScope) string {
	if len(scope.groupUndoTargets) > 1 {
		keys := make([]string, 0, len(scope.groupUndoTargets))
		for _, key := range scope.groupUndoTargets {
			keys = append(keys, base64.RawURLEncoding.EncodeToString([]byte(key)))
		}
		return groupUndoPrefix + scope.id + ":" + strings.Join(keys, ".")
	}
	if scope.undoTarget == "" {
		return ""
	}
	return "undo:" + scope.id + ":" + base64.RawURLEncoding.EncodeToString([]byte(scope.undoTarget))
}

func decodeRollingUndoHandle(handle string) (commit, key string, ok bool) {
	payload, ok := strings.CutPrefix(handle, "undo:")
	if !ok {
		return "", "", false
	}
	commit, encoded, found := strings.Cut(payload, ":")
	if !found || !snapshotMetadataID(commit) {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !strings.HasPrefix(string(raw), "table:") {
		return "", "", false
	}
	return commit, string(raw), true
}

// Group membership is validated against the commit and size stored for every
// key. Requiring distinct keys prevents a handle with a subset of the tables.
func decodeGroupUndoHandle(handle string) (string, []string, bool) {
	payload, ok := strings.CutPrefix(handle, groupUndoPrefix)
	commit, encoded, found := strings.Cut(payload, ":")
	if !ok || !found || !snapshotMetadataID(commit) {
		return "", nil, false
	}
	var keys []string
	for part := range strings.SplitSeq(encoded, ".") {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		key := string(raw)
		if err != nil || !strings.HasPrefix(key, "table:") ||
			len(keys) > 0 && keys[len(keys)-1] >= key {
			return "", nil, false
		}
		keys = append(keys, key)
	}
	return commit, keys, len(keys) > 1
}

func validRollingUndoHandle(handle string) bool {
	if isGroupUndoHandle(handle) {
		_, _, ok := decodeGroupUndoHandle(handle)
		return ok
	}
	_, _, ok := decodeRollingUndoHandle(handle)
	return ok
}

func (s *store) undoRollingSnapshotWrite(ctx context.Context, handle string) error {
	var commit string
	var keys []string
	var group int
	if isGroupUndoHandle(handle) {
		var ok bool
		commit, keys, ok = decodeGroupUndoHandle(handle)
		if !ok {
			return errorf(adbc.StatusInvalidArgument, "invalid undo handle")
		}
		group = len(keys)
	} else {
		id, key, ok := decodeRollingUndoHandle(handle)
		if !ok {
			return errorf(adbc.StatusInvalidArgument, "invalid undo handle")
		}
		commit, keys = id, []string{key}
	}
	if s.restrictedReader {
		return errorf(adbc.StatusUnauthorized, "restricted snapshot readers cannot undo writes")
	}
	if !s.snapshots {
		return undoUnavailable()
	}
	current, pin, err := s.acquireWritableSnapshot(ctx, nil)
	if err != nil {
		return err
	}
	defer pin.release()
	images := make([]snapshotUndoImage, 0, len(keys))
	for _, key := range keys {
		saved, err := s.checkRollingUndo(current, key, commit, group)
		if err != nil {
			return err
		}
		image, err := s.client.Get(current, snapshotWorkspace(saved.Source)+key).Result()
		if err == goredis.Nil {
			// A later publication can release the last reference to the old
			// image between checking its record and fetching the descriptor.
			if _, checkErr := s.checkRollingUndo(current, key, commit, group); checkErr != nil {
				return checkErr
			}
		}
		if err != nil {
			return wrapRedis(err, "failed to read the previous managed table version")
		}
		images = append(images, snapshotUndoImage{key: metaPrefix + key, image: image, record: saved})
	}
	return s.publishTableUndo(current, pin, images, "")
}

func rollingUndoConflict() error {
	return stateErrorf("40001", "the managed write is no longer the last undoable write to the table")
}

// checkRollingUndo also records the table descriptor dependency in ctx. A
// concurrent publication must preserve it for this caller to rebase.
func (s *store) checkRollingUndo(ctx context.Context, key string, commit string, group int) (rollingUndoRecord, error) {
	var saved rollingUndoRecord
	raw, err := s.client.HGet(ctx, snapshotMetadataGraph, "u:"+key).Bytes()
	if err == goredis.Nil {
		return saved, rollingUndoConflict()
	}
	if err != nil {
		return saved, wrapRedis(err, "failed to read managed undo record")
	}
	if err := json.Unmarshal(raw, &saved); err != nil || !snapshotMetadataID(saved.Source) ||
		!snapshotMetadataID(saved.Version) || !snapshotMetadataID(saved.Commit) {
		return saved, errorf(adbc.StatusIO, "invalid managed undo record")
	}
	if saved.Commit != commit || saved.Group != group {
		return saved, rollingUndoConflict()
	}
	if _, err := resolveSnapshotMetadata(ctx, key, false); err != nil {
		return saved, err
	}
	scope := snapshotOf(ctx)
	scope.metadataMu.Lock()
	owner := scope.metadata.reads[key]
	scope.metadataMu.Unlock()
	if owner != saved.Version {
		return saved, rollingUndoConflict()
	}
	return saved, nil
}
