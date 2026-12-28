// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type serverCapability struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type serverCapabilityGroup struct {
	Name   string             `json:"name"`
	Checks []serverCapability `json:"checks"`
}

const (
	capabilitySupported = "supported"
	capabilityMissing   = "missing"
	capabilityDenied    = "denied"
	capabilityUnknown   = "unknown"
)

// Driver-issued ARROW.* commands outside arrowDiscoveryCommands.
var arrowWorkloadCommands = []string{
	"ARROW.HAGGREGATE.DISTINCT",
	"ARROW.HAGGREGATE.PAGE",
	"ARROW.HCOMPUTE",
	"ARROW.HFILTER.ANTIBITMAP",
	"ARROW.HFILTER.BITMAP",
	"ARROW.HFILTER.PAGE",
	"ARROW.HFILTER.TYPED",
	"ARROW.HMGET.PRESENT",
	"ARROW.HMGET.TYPED",
	"ARROW.HMGET.WIDE",
	"ARROW.HSCAN.CANDIDATES",
	"ARROW.HSET.TYPED",
	"ARROW.HSET.TYPED.IF",
	"ARROW.LIMITS",
	"ARROW.SEGMENT.COHORT",
	"ARROW.SEGMENT.COHORT.V2",
	"ARROW.SEGMENT.GROUPCOUNT",
	"ARROW.SEGMENT.GROUPFILTER",
	"ARROW.SEGMENT.GROUPKEYS",
	"ARROW.SEGMENT.KEYSET",
	"ARROW.SEGMENT.KEYWITNESS",
	"ARROW.SEGMENT.KEYWITNESS.V2",
	"ARROW.SEGMENT.PREFIXAGG",
	"ARROW.SEGMENT.PREFIXKEYS",
	"ARROW.SEGMENT.PROJECT",
	"ARROW.SEGMENT.RANGECOUNT",
	"ARROW.SEGMENT.SET.V3",
	"ARROW.SEGMENT.STAR.JOINPLAN",
	"ARROW.SEGMENT.TABLEJOIN",
	"ARROW.SEGMENT.TABLEJOIN.DROP.V1",
	"ARROW.SEGMENT.TABLEJOIN.MULTIPLAN",
	"ARROW.SEGMENT.TABLEJOIN.PAIRCOUNT.V1",
	"ARROW.SEGMENT.TABLEJOIN.PLAN",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V10",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V11",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V12",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V13",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V14",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V15",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V16",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V17",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V18",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V2",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V3",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V4",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V5",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V6",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V7",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V8",
	"ARROW.SEGMENT.TABLEJOIN.PLAN.V9",
	"ARROW.SEGMENT.TABLEJOIN.POSITIVE.V1",
	"ARROW.SEGMENT.TABLEJOIN.POSITIVEPLAN.V1",
	"ARROW.SEGMENT.TOPK",
}

func redisCommandInfo(ctx context.Context, client goredis.UniversalClient, commands []string) ([]any, error) {
	args := make([]any, 2, len(commands)+2)
	args[0], args[1] = "COMMAND", "INFO"
	for _, name := range commands {
		args = append(args, name)
	}
	return client.Do(ctx, args...).Slice()
}

// A nil slot is evidence of a missing command only in a complete reply.
func commandCapabilities(names []string, reply []any, err error) []serverCapability {
	checks := make([]serverCapability, 0, len(names))
	discoveryDenied := redisCapabilityError(err) == capabilityDenied
	for i, name := range names {
		status := capabilityUnknown
		switch {
		case discoveryDenied:
			status = capabilityDenied
		case err == nil && i < len(reply):
			entry, _ := reply[i].([]any)
			if len(entry) > 0 {
				if got, ok := entry[0].(string); ok && strings.EqualFold(got, name) {
					status = capabilitySupported
				}
			} else if reply[i] == nil && len(reply) == len(names) {
				status = capabilityMissing
			}
		}
		checks = append(checks, serverCapability{name, status})
	}
	return checks
}

func redisCapabilityError(err error) string {
	if err == nil {
		return capabilitySupported
	}
	if native, ok := err.(interface {
		error
		RedisError()
	}); ok {
		message := strings.ToLower(native.Error())
		switch {
		case strings.HasPrefix(message, "noperm "):
			return capabilityDenied
		case strings.HasPrefix(message, "err unknown command "):
			return capabilityMissing
		}
	}
	return capabilityUnknown
}

// serverCapabilities uses the driver's credentials, TLS and topology settings.
// This connection only inspects the server; normal Open runs separately and
// may install Functions, create probe indexes and initialize the catalog.
func (d *databaseImpl) serverCapabilities(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cfg, err := d.clientConfig()
	if err != nil {
		return "", err
	}
	if cfg.single.Username == "" || cfg.single.Password == "" {
		return "", errorf(adbc.StatusInvalidArgument, "an explicit Redis ACL username and password are required")
	}
	cfg.direct = false
	cfg.single.OnConnect = requireRESP3
	cfg.cluster.OnConnect = requireRESP3
	t, _ := d.timeouts.resolve(cfg.single)
	client, err := d.connect(ctx, cfg, t)
	if err != nil {
		return "", err
	}
	defer client.Close()

	st := store{client: client}
	search := redisCapabilityError(st.searchDo(ctx, "", "FT._LIST").Err())
	info, infoErr := client.Info(ctx, "all").Result()
	eviction := redisCapabilityError(infoErr)
	if infoErr == nil {
		switch infoField(info, "maxmemory_policy") {
		case "":
			eviction = capabilityUnknown
		case "noeviction":
			eviction = capabilitySupported
		default:
			eviction = capabilityMissing
		}
	} else if eviction == capabilityMissing {
		eviction = capabilityUnknown // INFO unavailable gives no evidence of the policy.
	}

	common := []string{
		"FCALL", "FCALL_RO", "GET", "SET", "DEL", "SCAN",
		"HGET", "HGETALL", "HMGET", "HSET", "HDEL",
		"FT.INFO", "FT.SEARCH", "FT.AGGREGATE",
	}
	mode := []string{"FT.CREATE", "FT.DROPINDEX", "ZADD", "ZRANGE", "ZREM"}
	modeName := "Managed table commands"
	switch {
	case d.foreignIndexes && d.foreignIndexesMode == "unmanaged":
		mode, modeName = []string{"FT.CREATE", "FT.DROPINDEX", "PEXPIRETIME"}, "Unmanaged table commands (including dedicated replacement)"
	case d.liveTables:
		mode, modeName = []string{"HKEYS", "FT.CREATE", "FT.DROPINDEX", "PEXPIRETIME"}, "Live HASH table commands (including dedicated replacement)"
	}
	groups := []serverCapabilityGroup{
		{Name: "Connection checks", Checks: []serverCapability{
			{"RESP3", capabilitySupported},
			{"Redis Search (FT._LIST)", search},
			{"maxmemory-policy noeviction", eviction},
		}},
	}
	type commandGroup struct {
		label string
		names []string
	}
	commands := []commandGroup{
		{"Common driver commands", common},
		{modeName, mode},
		{"Search cursors (non-Flex queries)", []string{"FT.CURSOR"}},
		{"Initial Functions library installation", []string{"FUNCTION|LOAD"}},
	}
	if _, cluster := client.(*goredis.ClusterClient); cluster {
		commands = append(commands, commandGroup{"Cluster API commands", []string{"COMMAND", "CLUSTER|SHARDS", "CLUSTER|SLOTS"}})
	}
	arrowOptional := append(append([]string{}, arrowDiscoveryCommands[2:]...), arrowWorkloadCommands...)
	commands = append(commands,
		commandGroup{"Arrow transport commands (optional)", arrowDiscoveryCommands[:2]},
		commandGroup{"Additional ARROW.* commands (optional)", arrowOptional},
	)
	var names []string
	for _, group := range commands {
		names = append(names, group.names...)
	}
	reply, err := redisCommandInfo(ctx, client, names)
	groups[0].Checks = append(groups[0].Checks, serverCapability{"COMMAND INFO", redisCapabilityError(err)})
	checks := commandCapabilities(names, reply, err)
	for _, group := range commands {
		groups = append(groups, serverCapabilityGroup{group.label, checks[:len(group.names)]})
		checks = checks[len(group.names):]
	}
	report, err := json.Marshal(groups)
	return string(report), err
}
