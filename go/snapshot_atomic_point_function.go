// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// This fixed read holds the statement pin, runs the native proof
// commands as the caller, and retires the pin before returning the reply.
// All inputs are declared keys and are routed by the same shard command.
const snapshotAtomicPointFunctionLua = `
local function control(KEYS, ARGV)
` + snapshotControl + `
end
local expected,token,ttl,names,slot,suffix,bucketOwner,valueOwner,rawDescriptor,managed =
 ARGV[1],ARGV[2],ARGV[3],tonumber(ARGV[4]),ARGV[5],ARGV[6],ARGV[7],ARGV[8],ARGV[9],ARGV[10]
if #ARGV<11 or #ARGV>74 or #token~=32 or not names or names<0 or names>128 or names%1~=0 or
 #rawDescriptor>65536 or
 (managed~='0' and managed~='1') or #KEYS~=13+names+tonumber(managed) then
 return redis.error_reply('ERR invalid atomic point proof')
end
local n=6+names
local controls={}
for i=1,n do controls[i]=KEYS[i] end
local function clock_ms()
 local t=redis.call('TIME')
 return tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)
end
local function admit()
 -- With an empty reader directory, the catalog's field count is a
 -- conservative upper bound on live leases. The general admission still
 -- counts individual leases when that bound cannot prove capacity.
 local k,directory=controls[1],controls[6]
 if names==0 and k=='` + snapshotCatalogKey + `' and directory=='` + snapshotReaderDirectory + `' and
  redis.acl_check_cmd('HGETALL',k) and redis.acl_check_cmd('HLEN',k) and
  redis.call('HLEN',k)<128 and redis.call('SCARD',directory)==0 and
  (redis.call('MEMORY','USAGE',directory,'SAMPLES',0) or 0)<=262144 and
  redis.call('HGET',k,'format')=='17' and not redis.call('HGET',k,'p:'..token) then
  local root=redis.call('HGET',k,'root')
  if root then
   local expiry=clock_ms()+tonumber(ttl)
   redis.call('HSET',k,'p:'..token,cjson.encode({root=root,expires=expiry,writing=false}))
   return root,expiry
  end
 end
 return control(controls,{'acquire',token,'','',ttl,'','[]','5',tostring(names)})
end
local acquired,expiry=admit()
if type(acquired)~='string' then return acquired end
local same = acquired == expected
local success,payload
if same then
 success,payload=pcall(function ()
  local catalog,graph=KEYS[1],KEYS[2]
  local committed,root,bucket,bucketFields,descriptor,index,row=unpack(KEYS,n+1,n+7)
  local rawManifest=redis.call('HGET',catalog,'w:'..expected)
  if not rawManifest then return {0} end
  local manifest=cjson.decode(rawManifest)
  local rootCount=redis.call('HLEN',root)
  local directoryCount=redis.call('ZCARD',committed)
  if manifest.state~='committed' or rootCount>256 or manifest.metadata_buckets~=rootCount or
   manifest.metadata_keys~=directoryCount then return {0} end
  if not redis.acl_check_cmd('HGETALL',root) or redis.call('HGET',root,slot)~=bucketOwner then return {0} end
  local bucketRefs=redis.call('HMGET',graph,'n:'..bucketOwner..':'..slot,'b:'..bucketOwner..':'..slot)
  local bucketCount=redis.call('HLEN',bucket)
  local function positive(raw)
   return type(raw)=='string' and raw:match('^[1-9]%d*$') and
    (#raw<19 or (#raw==19 and raw<='9223372036854775807'))
  end
  if not positive(bucketRefs[2]) or bucketRefs[1]~=tostring(bucketCount) or
   redis.call('ZCARD',bucketFields)~=bucketCount or redis.call('HGET',bucket,suffix)~=valueOwner then return {0} end
  local valueRefs=redis.call('HMGET',graph,'e:'..descriptor,'v:'..descriptor)
  if valueRefs[1]~='1' or not positive(valueRefs[2]) or
   redis.call('EXISTS',descriptor)~=1 or redis.call('GET',descriptor)~=rawDescriptor then return {0} end
  local count,readiness=0,false
  if managed=='1' then
   if not redis.acl_check_cmd('FT.INFO',index) then return {0} end
   count=redis.call('ZCARD',KEYS[n+8])
  else
   local info=redis.call('FT.INFO',index)
   -- Retain only the fields used by the native index validator.
   local include={index_definition=true, indexing=true, percent_indexed=true,
    hash_indexing_failures=true, attributes=true}
   readiness={}
   local function add(k,v)
    if include[k] then
     readiness[#readiness+1]=k
     readiness[#readiness+1]=v
    end
   end
   if info.map then
    for k,v in pairs(info.map) do add(k,v) end
   else
    for i=1,#info,2 do add(info[i],info[i+1]) end
   end
   if #readiness==0 then readiness=info end
  end
  return {1,readiness,count,redis.call('HMGET',row,unpack(ARGV,11)),rawManifest,directoryCount,rootCount}
 end)
end
local finished
if expiry then
 -- The commands after admission only read. The enclosing function owns the
 -- slot until it returns, so the newly created pin still has its exact image.
 local valid=expiry>clock_ms()
 local removed=redis.call('HDEL',controls[1],'p:'..token)
 finished=valid and removed==1
else
 local result=control(controls,{'finish_read',token,'',expected,ttl,'','[]','5','0'})
 if type(result)=='table' then return result end
 finished=result==1
end
if not same or not success or not finished then return {0} end
return payload
`

var snapshotAtomicPointDigest = redisFunctionName(snapshotAtomicPointFunctionLua)

func runAtomicPointFunction(ctx context.Context, client goredis.UniversalClient, pin *snapshotPin, readerKeys, controls []any, hint *snapshotMetadataReadHint, index, row, directory string, fields []string) (any, int64, []any, error) {
	keyCount := len(controls) + len(readerKeys) + 7
	managed := "0"
	if directory != "" {
		managed = "1"
		keyCount++
	}
	args := make([]any, 0, 3+keyCount+10+len(fields))
	args = append(args, "FCALL", snapshotAtomicPointDigest, keyCount)
	args = append(args, controls...)
	args = append(args, readerKeys...)
	slot := snapshotMetadataSlot(hint.suffix)
	args = append(args, snapshotMetadataKeys(pin.root), snapshotMetadataMap(pin.root),
		snapshotMetadataBucket(hint.bucketOwner, slot), snapshotMetadataDirectory(hint.bucketOwner, slot),
		snapshotWorkspace(hint.valueOwner)+hint.suffix, index, row)
	if directory != "" {
		args = append(args, directory)
	}
	args = append(args, pin.root, pin.token, snapshotLease.Milliseconds(), len(readerKeys)-1,
		slot, hint.suffix, hint.bucketOwner, hint.valueOwner, hint.descriptor, managed)
	args = appendRedisStrings(args, fields)
	var info *goredis.Cmd
	var command *goredis.Cmd
	if directory != "" {
		// A managed index is owned by this immutable segment. The proxy
		// must run FT.INFO so the reply covers every Search shard. Accept
		// the observation only if the pinned command proves the same root.
		pipe := client.Pipeline()
		info = once(ctx, pipe, "FT.INFO", index)
		command = once(ctx, pipe, args...)
		_, pipelineErr := pipe.Exec(ctx)
		if pipelineErr != nil && !sameNativeRedisError(pipelineErr, info.Err()) &&
			!sameNativeRedisError(pipelineErr, command.Err()) {
			cleanupAtomicPointPin(ctx, pin)
			return nil, 0, nil, wrapRedis(transportContextError(ctx, pipelineErr), "atomic snapshot point read failed")
		}
	} else {
		command = once(ctx, client, args...)
	}
	values, err := command.Slice()
	if err != nil {
		if atomicPointRoutingRefusal(err) {
			if directory == "" {
				pin.store.atomicUnmanagedRoutingUnavailable.Store(true)
			}
			return nil, 0, nil, nil
		}
		if snapshotNativeRefusal(err, "reader namespace changed before mutation") {
			return nil, 0, nil, nil
		}
		cleanupAtomicPointPin(ctx, pin)
		return nil, 0, nil, wrapRedis(transportContextError(ctx, err), "atomic snapshot point read failed")
	}
	if len(values) == 1 && values[0] == int64(0) {
		return nil, 0, nil, nil
	}
	if len(values) != 7 || values[0] != int64(1) {
		cleanupAtomicPointPin(ctx, pin)
		return nil, 0, nil, errorf(adbc.StatusIO, "invalid atomic snapshot point proof reply")
	}
	count, countOK := values[2].(int64)
	cells, cellsOK := values[3].([]any)
	if !countOK || !cellsOK {
		return nil, 0, nil, errorf(adbc.StatusIO, "invalid atomic snapshot point row reply")
	}
	raw, manifestOK := values[4].(string)
	dirCount, dirOK := values[5].(int64)
	mapCount, mapOK := values[6].(int64)
	if !manifestOK || !dirOK || !mapOK || !validAtomicManifest(raw, dirCount, mapCount) {
		return nil, 0, nil, nil
	}
	reply := values[1]
	if info != nil {
		if info.Err() != nil {
			return nil, 0, nil, nil
		}
		reply = info.Val()
	}
	return reply, count, cells, cancelled(ctx)
}

func validAtomicManifest(raw string, directory, buckets int64) bool {
	var work struct {
		State   string `json:"state"`
		Count   *int64 `json:"metadata_keys"`
		Buckets *int64 `json:"metadata_buckets"`
	}
	return json.Unmarshal([]byte(raw), &work) == nil && work.State == "committed" &&
		work.Count != nil && *work.Count == directory && directory >= 0 &&
		work.Buckets != nil && *work.Buckets == buckets && buckets >= 0 && buckets <= 256
}
