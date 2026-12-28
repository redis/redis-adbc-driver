// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type databaseImpl struct {
	backend                    string
	clientIntegration          string
	writerAdmissionQueue       bool // process-local managed writer scheduling, opt-in
	snapshotCompactionDisabled bool // internal deterministic protocol-test fixture only
	// flexOption is adbc.redis.flex: "" (auto, the default), "true" or
	// "false". flexMemo keeps a definitive auto detection for later
	// connections (see resolveFlex).
	flexOption                  string
	flexMemo                    flexMemo
	usage                       usageState
	rbac                        *rbacManager
	retainedNamespace           string
	partitionControlPersistence string
	retainedLimits              retainedLimits
	readerOnly                  bool
	foreignIndexes              bool
	foreignIndexesMode          string
	foreignDiscovery            string
	liveTables                  bool
	schemaOwnershipLive         bool
	liveTablesExplicit          bool
	schemaOwnershipExplicit     bool
	schemaExplicit              bool
	driverbase.DatabaseImplBase

	partitionCount int // default copied into newly opened connections

	tlsCAFile    string
	uri          string
	address      string
	username     string
	password     string
	db           int
	schema       string
	pushdown     string
	queryWorkers int
	workerBudget *workerBudget
	// queryWorkersSet and workerBudgetSet record explicit worker options. With
	// Flex, flexQueryWorkers replaces whichever was left unset (flexWorkers).
	queryWorkersSet, workerBudgetSet bool
	flexWorkers                      sync.Once
	cluster                          string
	rekey                            bool
	numericResult                    ColType // adbc.redis.unconstrained_numeric
	// diagnosticsDir is adbc.redis.execution_diagnostics_file as a directory
	// for new connections (see execution_diagnostics_dir.go).
	diagnosticsDir string
	// diagOpts are the opt-in diagnostics aids (#760), copied to connections.
	diagOpts               diagnosticsOptions
	hashBatchReadsDisabled bool
	standardArrowProfile   bool
	arrowInsertBatchRows   int
	// stream is adbc.redis.stream_results and adbc.redis.stream_batch_rows.
	stream streamSettings
	// timeouts are adbc.redis.read_timeout and write_timeout (see
	// timeout.go).
	timeouts         timeoutSettings
	statementTimeout *time.Duration
	// timeZone is adbc.redis.time_zone (text "" if not set).
	timeZone paramValue
}

// clientConfig is what the driver makes its clients from (see newClient):
// go-redis's options for both kinds of client, from the URI (or the address
// and database) and the credentials.
type clientConfig struct {
	direct       bool
	identity     clientIdentity
	arrowInfo    *arrowModuleInfo
	writerDomain [32]byte // opaque, process-local scheduling identity only
	diagnostics  atomic.Pointer[executionDiagnostics]
	// single are a single-endpoint client's options.
	single *goredis.Options
	// cluster are an OSS Cluster API client's: the same, the URI's address
	// as the first seed node, and the URI's cluster parameters.
	cluster *goredis.ClusterOptions
	// clusterParams names the cluster parameters that the URI sets.
	clusterParams []string
}

// uriClusterParams are the URI parameters that go-redis parses for a
// cluster client only (ParseClusterURL), not for a single endpoint
// (ParseURL). The driver takes them when it connects to a cluster, except
// that it refuses to read from replicas (read_only, route_by_latency or
// route_randomly true): a replica may not have the driver's latest writes
// yet (a table just created, rows just written).
var uriClusterParams = []string{"addr", "max_redirects", "dialer_retries", "dialer_retry_timeout", "failing_timeout_seconds",
	"read_only", "route_by_latency", "route_randomly"}

// clientConfig returns the clients' options: from the URI, or the address
// and database, and the credentials.
func (d *databaseImpl) clientConfig() (*clientConfig, error) {
	opts := &goredis.Options{Addr: d.address, DB: d.db}
	var extra *goredis.ClusterOptions
	var params []string
	if d.uri != "" {
		var err error
		if opts, extra, params, err = parseURI(d.uri); err != nil {
			return nil, errorf(adbc.StatusInvalidArgument, "invalid URI: %v", err)
		}
	}
	caPath := d.tlsCAFile
	if caPath == "" && opts.TLSConfig != nil {
		caPath = os.Getenv("SSL_CERT_FILE")
	}
	if err := configureTLSRoots(opts, caPath); err != nil {
		return nil, err
	}
	if d.username != "" {
		opts.Username = d.username
	}
	if d.password != "" {
		opts.Password = d.password
	}
	// Require RESP3 for every endpoint and cluster node. go-redis can silently
	// fall back to RESP2 when HELLO fails, so verify each new connection too.
	opts.Protocol = 3
	version := "development"
	if d.DriverInfo != nil {
		value, _ := d.DriverInfo.GetInfoForInfoCode(adbc.InfoDriverVersion)
		if v, ok := value.(string); ok && v != driverbase.UnknownVersion {
			if formatted := strings.Join(strings.Fields(v), "-"); formatted != "" {
				version = formatted
			}
		}
	}
	mode := schemaOwnershipValue(d.schemaOwnershipLive)
	if d.foreignIndexesMode == "unmanaged" {
		mode = "unmanaged"
	}
	identity := clientIdentity{version: version, mode: mode, integration: d.clientIntegration}
	commands := identity.setInfo(false).commands()
	opts.OnConnect = func(ctx context.Context, conn *goredis.Conn) error {
		if err := requireModernConnection(ctx, conn); err != nil {
			return err
		}
		return sendClientIdentity(ctx, conn, commands)
	}
	// Suppress go-redis's own announcement so only the ADBC identity is sent.
	opts.DisableIdentity = true
	// Snapshot leases, cleanup and statement lifetimes need their context
	// deadlines enforced on socket I/O, independently of ordinary timeouts.
	opts.ContextTimeoutEnabled = true
	cfg := newClientConfig(opts)
	cfg.identity = identity
	cfg.direct = d.backend == "arrow"
	cfg.clusterParams = params
	if extra != nil {
		cfg.cluster.Addrs = append(cfg.cluster.Addrs, extra.Addrs[1:]...)
		cfg.cluster.MaxRedirects = extra.MaxRedirects
		cfg.cluster.DialerRetries = extra.DialerRetries
		cfg.cluster.DialerRetryTimeout = extra.DialerRetryTimeout
		cfg.cluster.FailingTimeoutSeconds = extra.FailingTimeoutSeconds
	}
	if d.writerAdmissionQueue {
		cfg.writerDomain = snapshotWriterDomain(cfg, caPath)
	}
	return cfg, nil
}

// requireRESP3 prevents go-redis's legacy handshake fallback from admitting a
// RESP2 connection. Credentials and client naming were already applied by the
// initial handshake, so the verification does not send them a second time.
func requireRESP3(ctx context.Context, conn *goredis.Conn) error {
	reply, err := conn.Hello(ctx, 3, "", "", "").Result()
	if err != nil {
		// go-redis unwraps initialization errors once; keep this diagnostic
		// as the returned error rather than exposing only the server error.
		return fmt.Errorf("RESP3 is required: HELLO 3 failed: %v", err)
	}
	if reply["proto"] != int64(3) {
		return fmt.Errorf("RESP3 is required: HELLO 3 did not confirm protocol 3")
	}
	return nil
}

type clientIdentity struct {
	version     string
	mode        string
	integration string
}

type clientSetInfo struct {
	LibName    string `json:"lib_name"`
	LibVersion string `json:"lib_version"`
}

func (i clientIdentity) setInfo(direct bool) clientSetInfo {
	transport := "go-redis"
	if direct {
		transport = "arrow"
	}
	name := "adbc-redis(" + transport + "," + i.mode
	if i.integration != "" {
		name += "," + i.integration
	}
	return clientSetInfo{
		LibName:    name + ")",
		LibVersion: i.version,
	}
}

func (i clientSetInfo) commands() [][]string {
	return [][]string{
		{"CLIENT", "SETINFO", "LIB-NAME", i.LibName},
		{"CLIENT", "SETINFO", "LIB-VER", i.LibVersion},
	}
}

func sendClientIdentity(ctx context.Context, conn *goredis.Conn, identity [][]string) error {
	replies, err := conn.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
		for _, args := range identity {
			pipe.Do(ctx, args[0], args[1], args[2], args[3])
		}
		return nil
	})
	// A server refusal is harmless. Check every reply so a refusal cannot
	// hide transport failure on a later command.
	for _, reply := range replies {
		if replyErr := reply.Err(); replyErr != nil {
			if _, refused := replyErr.(goredis.Error); !refused {
				return replyErr
			}
		}
	}
	if _, refused := err.(goredis.Error); refused {
		return nil
	}
	return err
}

// parseURI parses a URI with go-redis: its single-endpoint options, and
// (nil if the URI has none) its cluster parameters, which it names.
func parseURI(uri string) (opts *goredis.Options, cluster *goredis.ClusterOptions, params []string, err error) {
	// Parser errors can include credentials or raw option values. Return only driver-owned messages.
	u, err := url.Parse(uri)
	if err != nil {
		return nil, nil, nil, errors.New("malformed URL")
	}
	q := u.Query()
	if values, ok := q["protocol"]; ok && (len(values) != 1 || values[0] != "3") {
		return nil, nil, nil, fmt.Errorf("RESP3 is required; only protocol=3 is supported")
	}
	clusterQuery := url.Values{}
	for _, name := range uriClusterParams {
		if q.Has(name) {
			clusterQuery[name] = q[name]
			params = append(params, name)
			q.Del(name)
		}
	}
	if len(params) != 0 {
		u.RawQuery = q.Encode()
		uri = u.String()
	}
	if opts, err = goredis.ParseURL(uri); err != nil {
		return nil, nil, nil, errors.New("invalid Redis connection options")
	}
	if len(params) == 0 {
		return opts, nil, nil, nil
	}
	// ParseClusterURL's first seed is the URI's address.
	if cluster, err = goredis.ParseClusterURL("redis://seed?" + clusterQuery.Encode()); err != nil {
		return nil, nil, nil, errors.New("invalid Redis Cluster options")
	}
	for _, p := range []struct {
		name string
		on   bool
	}{{"read_only", cluster.ReadOnly}, {"route_by_latency", cluster.RouteByLatency}, {"route_randomly", cluster.RouteRandomly}} {
		if p.on {
			return nil, nil, nil, fmt.Errorf("%s is not supported: the driver reads from primaries only, so that it sees its own writes", p.name)
		}
	}
	return opts, cluster, params, nil
}

// newClientConfig returns the config of clients with the given options.
func newClientConfig(opts *goredis.Options) *clientConfig {
	return &clientConfig{single: opts, cluster: clusterOptions(opts)}
}

// clusterOptions returns a cluster client's options with the same settings
// as a single-endpoint client's, and its address as the seed node. go-redis
// gives every node's client the settings (ClusterOptions.clientOptions).
// Some mean something else on a cluster: pool_size and max_active_conns are
// per node, and max_retries is a node client's, within each of the cluster
// client's attempts (by default a node's client doesn't retry).
func clusterOptions(o *goredis.Options) *goredis.ClusterOptions {
	return &goredis.ClusterOptions{
		Addrs:      []string{o.Addr},
		ClientName: o.ClientName,
		Dialer:     o.Dialer,
		OnConnect:  o.OnConnect,

		Protocol:                     o.Protocol,
		Username:                     o.Username,
		Password:                     o.Password,
		CredentialsProvider:          o.CredentialsProvider,
		CredentialsProviderContext:   o.CredentialsProviderContext,
		StreamingCredentialsProvider: o.StreamingCredentialsProvider,
		AuthEmptyPassword:            o.AuthEmptyPassword,

		MaxRetries:      o.MaxRetries,
		MinRetryBackoff: o.MinRetryBackoff,
		MaxRetryBackoff: o.MaxRetryBackoff,

		DialTimeout:                o.DialTimeout,
		DialerRetries:              o.DialerRetries,
		DialerRetryTimeout:         o.DialerRetryTimeout,
		DialerRetryBackoff:         o.DialerRetryBackoff,
		ReadTimeout:                o.ReadTimeout,
		WriteTimeout:               o.WriteTimeout,
		ContextTimeoutEnabled:      o.ContextTimeoutEnabled,
		DrainOnContextTimeout:      o.DrainOnContextTimeout,
		ContextTimeoutDrainTimeout: o.ContextTimeoutDrainTimeout,

		MaxConcurrentDials:          o.MaxConcurrentDials,
		PoolFIFO:                    o.PoolFIFO,
		PoolSize:                    o.PoolSize,
		PoolTimeout:                 o.PoolTimeout,
		MinIdleConns:                o.MinIdleConns,
		MaxIdleConns:                o.MaxIdleConns,
		MaxActiveConns:              o.MaxActiveConns,
		ConnMaxIdleTime:             o.ConnMaxIdleTime,
		ConnMaxLifetime:             o.ConnMaxLifetime,
		ConnMaxLifetimeJitter:       o.ConnMaxLifetimeJitter,
		ConnMaxLifetimeReapInterval: o.ConnMaxLifetimeReapInterval,

		ReadBufferSize:          o.ReadBufferSize,
		WriteBufferSize:         o.WriteBufferSize,
		PipelineReadBufferSize:  o.PipelineReadBufferSize,
		PipelineWriteBufferSize: o.PipelineWriteBufferSize,
		PipelinePoolSize:        o.PipelinePoolSize,
		PipelineMinIdleConns:    o.PipelineMinIdleConns,
		AutoPipelineOptions:     o.AutoPipelineOptions,

		TLSConfig: o.TLSConfig,

		DisableIndentity:          o.DisableIndentity,
		DisableIdentity:           o.DisableIdentity,
		IdentitySuffix:            o.IdentitySuffix,
		UnstableResp3:             o.UnstableResp3,
		PushNotificationProcessor: o.PushNotificationProcessor,
		FailingTimeoutSeconds:     o.FailingTimeoutSeconds,
		MaintNotificationsConfig:  o.MaintNotificationsConfig,

		// The driver sets none of these (no client-side caching, metadata
		// routing or per-client recorder); copied so the two clients match.
		ClientSideCacheConfig:                  o.ClientSideCacheConfig,
		ClientSideCacheTrackingMode:            o.ClientSideCacheTrackingMode,
		ClientSideCacheable:                    o.ClientSideCacheable,
		ClientSideCacheStrategy:                o.ClientSideCacheStrategy,
		ClientSideCacheRefreshOnInvalidate:     o.ClientSideCacheRefreshOnInvalidate,
		ClientSideCacheCoalesceMisses:          o.ClientSideCacheCoalesceMisses,
		ClientSideCacheInvalidationBatchWindow: o.ClientSideCacheInvalidationBatchWindow,
		CommandMetadata:                        o.CommandMetadata,
		OTelRecorder:                           o.OTelRecorder,
	}
}

// dial connects to Redis as Open does, without checking the server or
// writing anything.
func (d *databaseImpl) dial(ctx context.Context) (client goredis.UniversalClient, cfg *clientConfig, t timeouts, writeFollows bool, err error) {
	if cfg, err = d.clientConfig(); err != nil {
		return nil, nil, t, false, err
	}
	if cfg.single.Username == "" || cfg.single.Password == "" {
		return nil, nil, t, false, errorf(adbc.StatusInvalidArgument, "an explicit Redis ACL username and password are required; anonymous and password-only connections are unsupported")
	}
	t, writeFollows = d.timeouts.resolve(cfg.single)
	client, err = d.connect(ctx, cfg, t)
	if hook := testHookDialed.Load(); hook != nil && err == nil {
		(*hook)(client)
	}
	return client, cfg, t, writeFollows, err
}

// testHookDialed, set only by tests, sees each client that dial connects,
// including those of the package-level APIs that dial their own.
var testHookDialed atomic.Pointer[func(goredis.UniversalClient)]

func (d *databaseImpl) Open(ctx context.Context) (_ adbc.ConnectionWithContext, err error) {
	defer func() { err = callerStopped(err, "connection open stopped") }()
	conn, err := d.openConnection(ctx)
	if err != nil {
		return nil, err
	}
	return driverbase.NewConnectionBuilder(conn).
		WithAutocommitSetter(conn).
		WithCurrentNamespacer(conn).
		WithDriverInfoPreparer(conn).
		WithTableTypeLister(conn).
		Connection(), nil
}

// Shared connection initialization for ADBC and native managed-table readers.
func (d *databaseImpl) openConnection(ctx context.Context) (*connectionImpl, error) {
	if d.liveTables && d.readerOnly {
		return nil, errorf(adbc.StatusInvalidArgument, "live tables cannot be enabled on a retained-result-only connection")
	}
	flex, _ := d.flexMode()
	if err := d.flexRefusals(flex); err != nil {
		return nil, err
	}
	u, err := d.usage.start()
	if err != nil {
		return nil, err
	}
	if u != nil {
		if v, ok := d.DriverInfo.GetInfoForInfoCode(adbc.InfoDriverVersion); ok {
			u.mu.Lock()
			u.data.DriverVersion, _ = v.(string)
			u.mu.Unlock()
		}
	}
	ok := false
	defer func() {
		if u != nil {
			u.connection(ok)
		}
	}()

	if d.readerOnly && d.retainedNamespace == "" {
		return nil, errorf(adbc.StatusInvalidArgument, "reader-only partitions require an explicit result namespace")
	}
	d.applyFlexWorkers(flex)
	client, cfg, t, writeFollows, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	st := &store{client: client, readerNamespace: snapshotReaderNamespace(cfg.single.Username), writerDomain: cfg.writerDomain, liveTables: d.liveTables, schemaOwnershipLive: d.schemaOwnershipLive, hashBatchReadsDisabled: d.hashBatchReadsDisabled, standardArrowProfile: d.standardArrowProfile}
	st.arrowInsertBatchRows = d.arrowInsertBatchRows
	if !d.readerOnly {
		if err := st.searchDo(ctx, "", "FT._LIST").Err(); err != nil {
			_ = client.Close()
			if _, stopped := ctxStatus(err); stopped {
				// A stopped caller says nothing about the server's modules:
				// CANCELLED/TIMEOUT, not NOT_IMPLEMENTED.
				return nil, wrapRedis(err, "failed to check for the search module")
			}
			return nil, errorf(adbc.StatusNotImplemented, "the Redis server does not provide the search (RediSearch) module: %v", err)
		}
		if flex, err = d.resolveFlex(ctx, st); err == nil {
			err = d.flexRefusals(flex)
		}
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		d.applyFlexWorkers(flex)
		if err := d.selectBackend(ctx, st, cfg, t, flex); err != nil {
			_ = client.Close()
			return nil, err
		}
		client = st.client
		probe, err := st.configureSearch(ctx, flex)
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		if probe == flexProbeIndexCap && d.Logger != nil {
			// The connection can still drop tables and reclaim indexes.
			d.Logger.Warn("Flex mode without its capability probe: Search on disk refused the probe's index at the shard's disk-index cap (SEARCH_DISK_CREATION); drop unused tables or run `redis-adbc sweep -apply` to free indexes")
		}
		// Statement snapshots are always enabled: a successful open leaves
		// st.snapshots set. Only reader-only connections skip the catalog.
		if err := st.openSnapshotCatalog(ctx, d.foreignIndexes || d.liveTables); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	if d.liveTables {
		if err := st.checkLiveNamespace(ctx); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	if st.snapshots && d.rbac != nil && !st.restrictedReader {
		if err := st.registerRBACReaderDomains(ctx, d.rbac); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	if st.snapshots && !st.restrictedReader {
		st.sweepTemp(ctx)
	}
	if !d.readerOnly {
		// Retired generations are garbage, not pending catalog changes. Like
		// temporary-object cleanup, collection must not prevent a restricted
		// reader from connecting. Keep retirement records for an authorized
		// connection to retry when cleanup commands are denied or fail.
		_ = st.collectMatviews(ctx)
	}
	st.foreignIndexes = d.foreignIndexes
	st.foreignIndexesMode = d.foreignIndexesMode
	st.foreignDiscovery = d.foreignDiscovery
	if st.snapshots && d.foreignIndexes && !st.restrictedReader && st.discoversAtOpen() {
		if err := st.refreshSnapshotForeign(ctx, false); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	conn := &connectionImpl{
		usage:              u,
		ConnectionImplBase: driverbase.NewConnectionImplBase(&d.DatabaseImplBase),
		partitionCount:     d.partitionCount,
		store:              st,
		rbac:               d.rbac,
		retainedNamespace:  d.retainedNamespace, retainedLimits: d.resultLimits(), readerOnly: d.readerOnly, partitionControlPersistence: d.partitionControlPersistence,
		sess:         d.newSession(),
		pushdown:     d.pushdown,
		queryWorkers: d.connectionQueryWorkers(flex),
		flex:         flex,
		workerBudget: d.workerBudget,
		rekey:        d.rekey,
		stream:       d.stream,
		// Copied: a later database change applies to new connections only.
		diagnosticsDir: d.diagnosticsDir,
		diagOpts:       d.diagOpts,
		numericResult:  d.numericResult,
		clientCfg:      cfg,
		timeouts:       t,
		writeFollows:   writeFollows,
	}
	if d.readerOnly {
		conn.version = "unknown"
	}
	if cfg.single.Username != "" {
		conn.sess.user = cfg.single.Username
	}
	if st.snapshots && !d.snapshotCompactionDisabled && !st.restrictedReader {
		st.startSnapshotCompactor(cfg, t)
	}
	ok = true
	return conn, nil
}

// flexMemo is a database handle's definitive adbc.redis.flex=auto result.
type flexMemo struct {
	mu          sync.Mutex
	known, flex bool
}

// flexMode reports whether connections use Flex mode, and whether that is
// already decided: explicitly, or by an earlier connection's detection.
func (d *databaseImpl) flexMode() (flex, known bool) {
	switch d.flexOption {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	d.flexMemo.mu.Lock()
	defer d.flexMemo.mu.Unlock()
	return d.flexMemo.flex, d.flexMemo.known
}

// resolveFlex decides a connection's mode, probing with adbc.redis.flex=auto
// until one probe is definitive. An undecided probe keeps default mode for
// this connection only; an uncertain one fails the connection.
func (d *databaseImpl) resolveFlex(ctx context.Context, st *store) (bool, error) {
	if flex, known := d.flexMode(); known {
		return flex, nil
	}
	found, err := st.detectSearchOnFlex(ctx)
	if err != nil || found == flexUndecided {
		st.flexUndecided = err == nil
		return false, err
	}
	d.flexMemo.mu.Lock()
	defer d.flexMemo.mu.Unlock()
	d.flexMemo.known, d.flexMemo.flex = true, found == flexDetected
	return d.flexMemo.flex, nil
}

// flexRefusals rejects options that Flex mode doesn't support. Live tables are
// supported: Flex mode gives their driver-owned indexes plain attributes
// (setLiveIndexMode).
func (d *databaseImpl) flexRefusals(flex bool) error {
	if flex && d.foreignIndexes && d.foreignIndexesMode != "unmanaged" {
		return flexUnsupported("foreign_indexes")
	}
	return nil
}

// connect opens a single-endpoint or OSS Cluster API client, depending on
// the cluster option and (for "auto") what the server reports.
func (d *databaseImpl) connect(ctx context.Context, cfg *clientConfig, t timeouts) (goredis.UniversalClient, error) {
	if cfg.direct {
		if d.cluster == "true" || len(cfg.clusterParams) != 0 {
			return nil, errorf(adbc.StatusNotImplemented, "Arrow backend requires a single Redis database endpoint")
		}
		client := newClient(cfg, false, t)
		if err := client.Ping(ctx).Err(); err != nil {
			_ = client.Close()
			return nil, wrapRedis(err, "failed to connect to Redis")
		}
		if d.cluster != "false" {
			info, _ := client.Info(ctx, "cluster").Result()
			if strings.Contains(info, "cluster_enabled:1") {
				_ = client.Close()
				return nil, errorf(adbc.StatusNotImplemented, "Arrow backend requires a single Redis database endpoint")
			}
		}
		if err := checkArrowModule(ctx, client); err != nil {
			_ = client.Close()
			return nil, err
		}
		cfg.arrowInfo = client.(*directRedisClient).moduleInfo
		// Functions belong to the server, so execution and maintenance
		// pools on this endpoint can use the same installed library.
		if err := ensureRedisFunctions(ctx, client); err != nil {
			_ = client.Close()
			return nil, wrapRedis(err, "Redis Functions initialization failed")
		}
		return client, nil
	}
	if d.cluster == "false" && len(cfg.clusterParams) > 0 {
		return nil, clusterParamsError(cfg.clusterParams, OptionStringCluster+" is false")
	}
	useCluster := d.cluster == "true"
	if d.cluster != "true" {
		single := newClient(cfg, false, t)
		if err := single.Ping(ctx).Err(); err != nil {
			_ = single.Close()
			return nil, wrapRedis(err, "failed to connect to Redis")
		}
		if d.cluster == "false" {
			return single, nil
		}
		// Proxied databases (Redis Cloud, Redis Software) report
		// cluster_enabled:0 or reject the section; both mean single endpoint.
		info, err := single.Info(ctx, "cluster").Result()
		if stop := cancelled(ctx); stop != nil {
			_ = single.Close()
			return nil, stop
		}
		if err != nil || !strings.Contains(info, "cluster_enabled:1") {
			if len(cfg.clusterParams) > 0 {
				_ = single.Close()
				return nil, clusterParamsError(cfg.clusterParams, "the server is a single endpoint")
			}
			return single, nil
		}
		_ = single.Close()
		useCluster = true
	}
	if !useCluster {
		return nil, errorf(adbc.StatusInternal, "unreachable")
	}
	if cfg.single.DB != 0 {
		return nil, errorf(adbc.StatusInvalidArgument, "Redis Cluster only supports database 0 (got %d)", cfg.single.DB)
	}
	cluster := newClient(cfg, true, t)
	if err := cluster.Ping(ctx).Err(); err != nil {
		_ = cluster.Close()
		return nil, wrapRedis(err, "failed to connect to Redis Cluster")
	}
	return cluster, nil
}

// selectBackend runs before a store opens its catalog or starts any
// background work. The connection keeps its selected backend for its lifetime.
func (d *databaseImpl) selectBackend(ctx context.Context, st *store, cfg *clientConfig, t timeouts, flex bool) error {
	if d.backendName() == "arrow" {
		direct := st.client.(*directRedisClient)
		flexModule := direct.flexHashReads
		if flex && !flexModule {
			return errorf(adbc.StatusNotImplemented, "Arrow backend on Redis Flex requires the Arrow Flex HASH read module")
		}
		if !flex && flexModule {
			return errorf(adbc.StatusNotImplemented, "Arrow Flex HASH read module requires Redis Flex mode")
		}
		return nil
	}
	if d.backendName() != "auto" || st.flexUndecided {
		return nil
	}
	if _, single := st.client.(*goredis.Client); !single {
		return nil
	}
	cfg.direct = true
	candidate := newClient(cfg, false, t).(*directRedisClient)
	// Use the established go-redis socket for the required-command probe.
	// A module-free endpoint never needs to open the direct client.
	available, err := probeArrowModule(ctx, st.client, candidate, true)
	available = available && flex == candidate.flexHashReads
	if err == nil && available {
		if err = ensureRedisFunctions(ctx, candidate); err != nil {
			err = wrapRedis(err, "Redis Functions initialization failed")
		}
	}
	if err != nil || !available {
		_ = candidate.Close()
		cfg.direct = false
		return err
	}
	_ = st.client.Close()
	cfg.arrowInfo = candidate.moduleInfo
	st.client = candidate
	if hook := testHookDialed.Load(); hook != nil {
		(*hook)(candidate)
	}
	return nil
}

func checkArrowModule(ctx context.Context, client goredis.UniversalClient) error {
	available, err := probeArrowModule(ctx, client, client, false)
	if err != nil {
		return err
	}
	if !available {
		return errorf(adbc.StatusNotImplemented, "Arrow backend requires the Apache Arrow Redis module with ARROW.HMGET and ARROW.HGETALL")
	}
	return nil
}

func arrowDiscoveryUnavailable(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := strings.ToLower(native.Error())
	return strings.HasPrefix(message, "noperm ") ||
		strings.HasPrefix(message, "err unknown command ") ||
		strings.HasPrefix(message, "err unknown subcommand ")
}

var arrowDiscoveryCommands = []string{
	"ARROW.HMGET",
	"ARROW.HGETALL",
	"ARROW.HAGGREGATE",
	"ARROW.HAGGREGATE.BULK",
	"ARROW.HFILTER",
	"ARROW.SEGMENT.SET",
	"ARROW.SEGMENT.REDUCE",
	"ARROW.SEGMENT.GROUPSUM",
	"ARROW.SEGMENT.STAR.PLAN",
	"ARROW.SEGMENT.STAR",
	"ARROW.SEGMENT.STAR.FUSEDPLAN",
	arrowSegmentFactReduceCommand,
	arrowSegmentPutWideCommand,
	"ARROW.FLEX.INFO",
	arrowModuleInfoCommand,
	"ARROW.SEARCH",
	arrowGuardedHashCommand,
	packedHashInsert,
	packedHashInsertIf,
}

func probeArrowModule(ctx context.Context, baseProbe, candidate goredis.UniversalClient, auto bool) (bool, error) {
	commands, err := redisCommandInfo(ctx, baseProbe, arrowDiscoveryCommands)
	if err != nil {
		if auto && arrowDiscoveryUnavailable(err) {
			return false, cancelled(ctx)
		}
		return false, wrapRedis(err, "failed to check for the Apache Arrow Redis module")
	}
	if len(commands) < 2 || commands[0] == nil || commands[1] == nil {
		return false, cancelled(ctx)
	}
	if direct, ok := candidate.(*directRedisClient); ok {
		direct.flexHashReads = len(commands) >= 14 && commands[13] != nil
		if len(commands) >= 15 && commands[14] != nil {
			info, err := readArrowModuleInfo(ctx, baseProbe)
			if err != nil {
				if !arrowDiscoveryUnavailable(err) {
					var ae adbc.Error
					if errors.As(err, &ae) {
						if auto && ae.Code == adbc.StatusNotImplemented {
							return false, cancelled(ctx)
						}
						return false, err
					}
					return false, wrapRedis(err, "failed to read Arrow module capabilities")
				}
				// Older ACLs can allow the HASH commands without ARROW.INFO.
			} else {
				direct.moduleInfo = info
				direct.flexHashReads = info.StorageModes[0] == "flex-v2"
			}
		}
		direct.arrowSearchBridge = len(commands) >= 16 && commands[15] != nil
		direct.guardedHashRead = len(commands) >= 17 && commands[16] != nil
		direct.packedHashInsert = len(commands) >= 18 && commands[17] != nil
		direct.packedHashInsertIf = len(commands) >= 19 && commands[18] != nil
		if direct.flexHashReads && !direct.moduleInfo.supports(arrowFeatureCompute) &&
			!direct.moduleInfo.supports(arrowFeatureSegments) && !direct.moduleInfo.supports(arrowFeatureHashWrite) &&
			!direct.moduleInfo.supports(arrowFeatureSearchBridge) {
			// Legacy Flex builds advertise only baseline HASH reads.
			return true, cancelled(ctx)
		}
		direct.hashAggregate = len(commands) >= 3 && commands[2] != nil
		direct.hashAggregateBulk = len(commands) >= 4 && commands[3] != nil
		direct.hashFilter = len(commands) >= 5 && commands[4] != nil
		direct.segmentReduce = len(commands) >= 7 && commands[5] != nil && commands[6] != nil
		direct.segmentGroup = len(commands) >= 8 && commands[7] != nil
		direct.segmentStar = len(commands) >= 10 && commands[8] != nil && commands[9] != nil
		direct.segmentFused = len(commands) >= 11 && commands[10] != nil
		direct.segmentFactReduce = len(commands) >= 12 && commands[11] != nil
		direct.segmentProjectionWide = direct.segmentReduce && len(commands) >= 13 && commands[12] != nil
		// Keep the established module command-info probe bounded as
		// additional optimizations are discovered on the same connection.
		optional, err := direct.Do(ctx, "COMMAND", "INFO",
			"ARROW.HFILTER.BITMAP", "ARROW.SEGMENT.STAR.JOINPLAN", "ARROW.SEGMENT.COHORT",
			arrowTableJoinPlanCommand, arrowTableJoinCommand, arrowMultiJoinPlanCommand, arrowGroupedMembershipCommand, arrowTableJoinExecutionCommand,
			arrowSegmentGroupCountCommand, arrowTableJoinExpandedCommand, arrowSegmentKeysetCommand, arrowTableJoinProjectionCommand,
			arrowTableJoinExpressionCommand, arrowSegmentKeyWitnessCommand, "ARROW.HFILTER.ANTIBITMAP", arrowTableJoinConditionalCommand, arrowTableJoinTextAnyCommand, arrowSegmentPrefixAggregateCommand, arrowSegmentRangeCountCommand, arrowSegmentCompactKeyWitnessCommand, arrowTableJoinAntiPlanCommand, arrowTableJoinIntegerSetCommand,
			arrowPositiveJoinPlanCommand, arrowPositiveJoinCommand, arrowTableJoinIntRangeCommand, arrowTableJoinDropCommand, arrowDecimalCohortCommand, arrowTableJoinDateSetCommand, arrowSegmentGroupKeysCommand, arrowTableJoinIntegerORCommand, arrowTableJoinMixedWhereCommand, arrowSegmentPrefixKeysCommand, arrowTableJoinMixedWherePrefixCommand, arrowTableJoinTypedGroupsCommand, arrowTableJoinBuildBitmapCommand, arrowTableJoinJoinedEqualCommand, "ARROW.HMGET.TYPED", arrowHashAggregateDistinctCommand, arrowWideHashCommand, arrowTypedInsertCommand, arrowTypedInsertIfCommand, arrowSegmentTopKCommand, arrowTableJoinGroupMembershipCommand, arrowCompositeIntermediateCommand, "ARROW.HFILTER.TYPED", "ARROW.SEGMENT.PROJECT", "ARROW.SEGMENT.SET.V3", arrowInsertLimitsCommand, arrowSourceProjectionCommand).Slice()
		if err != nil {
			if auto && arrowDiscoveryUnavailable(err) {
				return false, cancelled(ctx)
			}
			return false, wrapRedis(err, "failed to check Arrow module query optimizations")
		}
		direct.hashFilterBitmap = len(optional) >= 1 && optional[0] != nil
		direct.segmentJoin = len(optional) >= 2 && optional[1] != nil
		direct.segmentCohort = len(optional) >= 3 && optional[2] != nil
		direct.segmentTableJoin = len(optional) >= 5 && optional[3] != nil && optional[4] != nil
		direct.segmentMultiJoin = direct.segmentTableJoin && len(optional) >= 6 && optional[5] != nil
		direct.segmentGroupedMembership = len(optional) >= 7 && optional[6] != nil
		direct.segmentJoinExecution = direct.segmentTableJoin && len(optional) >= 8 && optional[7] != nil
		direct.segmentGroupCount = len(optional) >= 9 && optional[8] != nil
		direct.segmentKeyset = len(optional) >= 11 && optional[10] != nil
		direct.segmentKeyWitness = len(optional) >= 14 && optional[13] != nil
		direct.hashFilterAntiBitmap = len(optional) >= 15 && optional[14] != nil
		direct.segmentJoinExpanded = direct.segmentMultiJoin && direct.segmentJoinExecution && len(optional) >= 10 && optional[9] != nil
		direct.segmentJoinProjection = direct.segmentJoinExpanded && len(optional) >= 12 && optional[11] != nil
		direct.segmentJoinExpressions = direct.segmentJoinExecution && len(optional) >= 13 && optional[12] != nil
		direct.segmentJoinConditionalSums = direct.segmentJoinExpressions && len(optional) >= 16 && optional[15] != nil
		direct.segmentJoinTextAny = direct.segmentJoinConditionalSums && direct.segmentJoinProjection && len(optional) >= 17 && optional[16] != nil
		direct.segmentPrefixAggregate = len(optional) >= 18 && optional[17] != nil
		direct.segmentRangeCount = len(optional) >= 19 && optional[18] != nil
		direct.segmentCompactKeyWitness = len(optional) >= 20 && optional[19] != nil
		direct.segmentJoinWitness = direct.segmentJoinExpressions && len(optional) >= 17 && optional[16] != nil
		direct.segmentJoinAnti = direct.segmentJoinTextAny && len(optional) >= 21 && optional[20] != nil
		direct.segmentJoinIntegerSets = direct.segmentJoinProjection && len(optional) >= 22 && optional[21] != nil
		direct.segmentPositiveJoin = len(optional) >= 24 && optional[22] != nil && optional[23] != nil
		direct.segmentJoinIntRanges = direct.segmentJoinProjection && len(optional) >= 25 && optional[24] != nil
		direct.segmentJoinDateSets = direct.segmentJoinProjection && len(optional) >= 28 && optional[27] != nil
		direct.segmentJoinDrop = direct.segmentTableJoin && len(optional) >= 26 && optional[25] != nil
		direct.segmentDecimalCohort = direct.segmentReduce && len(optional) >= 27 && optional[26] != nil
		direct.segmentGroupKeys = len(optional) >= 29 && optional[28] != nil
		direct.segmentJoinLocalIntegerOR = direct.segmentJoinProjection && len(optional) >= 30 && optional[29] != nil
		direct.segmentJoinMixedWhere = direct.segmentJoinProjection && len(optional) >= 31 && optional[30] != nil
		direct.segmentPrefixKeys = len(optional) >= 32 && optional[31] != nil
		direct.segmentJoinMixedWherePrefix = direct.segmentJoinProjection && len(optional) >= 33 && optional[32] != nil
		direct.segmentJoinTypedGroups = direct.segmentJoinExecution && len(optional) >= 34 && optional[33] != nil
		direct.segmentJoinBuildBitmap = direct.segmentJoinProjection && len(optional) >= 35 && optional[34] != nil
		direct.typedFilter = len(optional) >= 45 && optional[44] != nil
		direct.segmentProject = len(optional) >= 46 && optional[45] != nil
		direct.segmentScan = len(optional) >= 47 && optional[46] != nil
		direct.insertLimits = len(optional) >= 48 && optional[47] != nil
		direct.hashPresent = len(optional) >= 49 && optional[48] != nil
		direct.typedHash = len(optional) >= 37 && optional[36] != nil
		direct.segmentJoinJoinedEqual = direct.segmentJoinProjection && len(optional) >= 36 && optional[35] != nil
		direct.segmentCompositeIntermediate = direct.segmentJoinProjection && len(optional) >= 44 && optional[43] != nil
		direct.segmentJoinGroupMembership = direct.segmentJoinProjection && len(optional) >= 43 && optional[42] != nil
		direct.hashAggregateDistinct = direct.hashAggregate && len(optional) >= 38 && optional[37] != nil
		direct.hashWide = len(optional) >= 39 && optional[38] != nil
		direct.typedInsert = len(optional) >= 40 && optional[39] != nil
		direct.typedInsertIf = len(optional) >= 41 && optional[40] != nil
		direct.segmentTopK = len(optional) >= 42 && optional[41] != nil
	}
	return true, cancelled(ctx)
}

// clusterParamsError is the error for a URI with cluster parameters when
// the client is a single endpoint's.
func clusterParamsError(params []string, why string) error {
	verb := "applies"
	if len(params) > 1 {
		verb = "apply"
	}
	return errorf(adbc.StatusInvalidArgument, "invalid URI: %s %s only to a Redis Cluster (OSS Cluster API), and %s",
		strings.Join(params, ", "), verb, why)
}

func (d *databaseImpl) Close(ctx context.Context) error {
	d.usage.close()
	if d.rbac != nil {
		d.rbac.client.CloseIdleConnections()
	}
	return nil
}

func (d *databaseImpl) GetOption(ctx context.Context, key string) (string, error) {
	if key == "adbc.redis.server_capabilities" {
		return d.serverCapabilities(ctx)
	}
	if key == OptionStringBackend {
		return d.backendName(), nil
	}
	if key == OptionStringArrowProfile {
		return arrowProfileName(d.standardArrowProfile), nil
	}
	if key == OptionStringFlex {
		if d.flexOption == "" {
			return "auto", nil
		}
		return d.flexOption, nil
	}
	if strings.HasPrefix(key, usagePrefix) {
		return d.usage.get(key)
	}
	switch key {
	case OptionStringClientIntegration:
		return d.clientIntegration, nil
	case OptionStringStatementSnapshots:
		return "true", nil
	case OptionStringWriterAdmissionQueue:
		return strconv.FormatBool(d.writerAdmissionQueue), nil
	case OptionStringPartitionControlPersistence:
		if d.partitionControlPersistence == "" {
			return "auto", nil
		}
		return d.partitionControlPersistence, nil
	case OptionStringPartitionResultNamespace:
		return d.retainedNamespace, nil
	case OptionStringPartitionReaderOnly:
		return strconv.FormatBool(d.readerOnly), nil
	case OptionStringPartitionResultLimits:
		return retainedJSON(d.resultLimits()), nil
	}
	if key == OptionStringLiveTables {
		return strconv.FormatBool(d.liveTables), nil
	}
	if key == OptionStringSchemaOwnership {
		return schemaOwnershipValue(d.schemaOwnershipLive), nil
	}
	if key == OptionStringForeignIndexes {
		return strconv.FormatBool(d.foreignIndexes), nil
	}
	if key == OptionStringForeignIndexesMode {
		return parseTableMode(d.foreignIndexesMode)
	}
	if key == OptionStringForeignIndexesDiscovery {
		return parseForeignDiscovery(d.foreignDiscovery)
	}
	switch key {
	case adbc.OptionKeyURI:
		return d.uri, nil
	case adbc.OptionKeyUsername:
		return d.username, nil
	case OptionStringAddress:
		return d.address, nil
	case OptionIntDB:
		return strconv.Itoa(d.db), nil
	case OptionStringDefaultSchema:
		return d.schema, nil
	case OptionStringAggregatePushdown:
		return d.pushdown, nil
	case OptionStringQueryWorkerBudget, OptionIntQueryWorkersActive, OptionIntQueryWorkersQueued, OptionStringQueryWorkerTuning:
		return d.workerBudget.option(key), nil
	case OptionIntPartitionCount:
		return strconv.Itoa(effectivePartitionCount(d.partitionCount)), nil
	case OptionStringQueryWorkers:
		flex, _ := d.flexMode()
		return strconv.Itoa(effectiveQueryWorkers(d.connectionQueryWorkers(flex))), nil
	case OptionStringTLSCAFile:
		return d.tlsCAFile, nil
	case OptionStringArrowInsertBatchRows:
		return arrowInsertBatchRowsName(d.arrowInsertBatchRows), nil
	case OptionStringCluster:
		return d.cluster, nil
	case OptionStringRenameRekey:
		return strconv.FormatBool(d.rekey), nil
	case OptionStringUnconstrainedNumeric:
		return formatUnconstrainedNumeric(d.numericResult), nil
	case OptionStringExecutionDiagnosticsFile:
		return d.diagnosticsDir, nil
	case OptionStringHashBatchReads:
		return strconv.FormatBool(!d.hashBatchReadsDisabled), nil
	case OptionIntExecutionDiagnosticsStages, OptionStringExecutionHeapProfileDir:
		v, _ := d.diagOpts.get(key)
		return v, nil
	case OptionStringStreamResults, OptionIntStreamBatchRows, OptionIntStreamBatchBytes:
		return d.stream.get(key), nil
	case OptionStringStatementTimeout:
		return formatTimeout(statementTimeoutDefault(d.statementTimeout)), nil
	case OptionStringReadTimeout, OptionStringWriteTimeout:
		// The timeout a connection opened now gets.
		opts := &goredis.Options{}
		if cfg, err := d.clientConfig(); err == nil {
			opts = cfg.single
		}
		t, _ := d.timeouts.resolve(opts)
		if key == OptionStringReadTimeout {
			return formatTimeout(t.read), nil
		}
		return formatTimeout(t.write), nil
	case OptionStringTimeZone:
		if d.timeZone.text == "" {
			return utcParam.text, nil
		}
		return d.timeZone.text, nil
	}
	return d.DatabaseImplBase.GetOption(ctx, key)
}

func (d *databaseImpl) backendName() string {
	if d.backend == "" {
		return "auto"
	}
	return d.backend
}

func backendName(direct bool) string {
	if direct {
		return "arrow"
	}
	return "native"
}

func (d *databaseImpl) SetOption(ctx context.Context, key, value string) error {
	if key == OptionStringBackend {
		if value != "auto" && value != "native" && value != "arrow" {
			return errorf(adbc.StatusInvalidArgument, "backend must be auto, native, or arrow")
		}
		d.backend = value
		return nil
	}
	if key == OptionStringArrowProfile {
		switch value {
		case "fastest":
			d.standardArrowProfile = false
		case "standard":
			d.standardArrowProfile = true
		default:
			return errorf(adbc.StatusInvalidArgument, "%s must be fastest or standard", key)
		}
		return nil
	}
	if key == OptionStringTelemetryFlush {
		if value != "true" {
			return errorf(adbc.StatusInvalidArgument, "telemetry flush must be true")
		}
		return d.usage.flush(ctx)
	}
	if strings.HasPrefix(key, usagePrefix) {
		return d.usage.set(key, value)
	}
	switch key {
	case OptionStringClientIntegration:
		if strings.IndexFunc(value, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
				r >= '0' && r <= '9' || r == '-' || r == '_')
		}) >= 0 {
			return errorf(adbc.StatusInvalidArgument, "%s must contain only ASCII letters, digits, hyphens or underscores", key)
		}
		d.clientIntegration = value
	case OptionStringWriterAdmissionQueue:
		if value != "true" && value != "false" {
			return errorf(adbc.StatusInvalidArgument, "%s must be true or false", key)
		}
		d.writerAdmissionQueue = value == "true"
	case OptionStringStatementSnapshots:
		if value != "true" {
			return errorf(adbc.StatusInvalidArgument, "managed-table statement snapshots are always enabled; %s cannot be disabled", key)
		}
	case OptionStringRBAC:
		r, err := newRBAC(value)
		if err != nil {
			return err
		}
		if d.rbac != nil {
			d.rbac.client.CloseIdleConnections()
		}
		d.rbac = r
	case OptionStringPartitionControlPersistence:
		if value != "auto" && value != "guaranteed" {
			return errorf(adbc.StatusInvalidArgument, "partition_control_persistence must be auto or guaranteed")
		}
		d.partitionControlPersistence = value
	case OptionStringPartitionResultNamespace:
		if value != "" && !retainedNamespace.MatchString(value) {
			return errorf(adbc.StatusInvalidArgument, "invalid retained result namespace")
		}
		d.retainedNamespace = value
	case OptionStringPartitionReaderOnly:
		if value != "true" && value != "false" {
			return errorf(adbc.StatusInvalidArgument, "partition_reader_only must be true or false")
		}
		d.readerOnly = value == "true"
		d.resolveOwnershipDefaults()
	case OptionStringPartitionResultLimits:
		limits := defaultRetainedLimits()
		if err := retainedDecodeOptions(value, &limits); err != nil {
			return err
		}
		if !limits.valid() {
			return errorf(adbc.StatusInvalidArgument, "invalid retained result limits")
		}
		d.retainedLimits = limits
	case OptionStringFlex:
		switch value {
		case "auto":
			d.flexOption = ""
		case "true", "false":
			d.flexOption = value
		default:
			return errorf(adbc.StatusInvalidArgument, "flex must be auto, true or false")
		}
	case OptionStringLiveTables:
		if value != "true" && value != "false" {
			return errorf(adbc.StatusInvalidArgument, "live_tables must be true or false")
		}
		d.liveTables = value == "true"
		d.liveTablesExplicit = true
		d.resolveOwnershipDefaults()
	case OptionStringSchemaOwnership:
		live, err := parseSchemaOwnership(value)
		if err != nil {
			return err
		}
		d.schemaOwnershipLive = live
		d.schemaOwnershipExplicit = true
		d.resolveOwnershipDefaults()
	case OptionStringForeignIndexes:
		v, err := parseForeignIndexes(value)
		if err != nil {
			return err
		}
		d.foreignIndexes = v
	case OptionStringForeignIndexesMode:
		mode, err := parseTableMode(value)
		if err != nil {
			return err
		}
		d.foreignIndexesMode = mode
		d.resolveOwnershipDefaults()
	case OptionStringForeignIndexesDiscovery:
		discovery, err := parseForeignDiscovery(value)
		if err != nil {
			return err
		}
		d.foreignDiscovery = discovery
	case adbc.OptionKeyURI:
		d.uri = value
	case adbc.OptionKeyUsername:
		d.username = value
	case adbc.OptionKeyPassword:
		d.password = value
	case OptionStringAddress:
		d.address = value
	case OptionIntDB:
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return errorf(adbc.StatusInvalidArgument, "invalid %s: %q", key, value)
		}
		d.db = n
	case OptionStringDefaultSchema:
		if err := validateLogicalSchema(value); err != nil {
			return err
		}
		if value == "" {
			return errorf(adbc.StatusInvalidArgument, "%s must not be empty", key)
		}
		if reservedSchema(value) {
			return errorf(adbc.StatusInvalidArgument, "%s: schema name %q is reserved for temporary tables and views", key, value)
		}
		d.schema = value
		d.schemaExplicit = true
	case OptionIntPartitionCount:
		n, err := parsePartitionCount(value)
		if err != nil {
			return err
		}
		d.partitionCount = n
	case OptionStringQueryWorkerBudget:
		if err := d.workerBudget.configure(value); err != nil {
			return err
		}
		d.workerBudgetSet = true
	case OptionStringQueryWorkers:
		if value == "auto" {
			d.queryWorkers, d.queryWorkersSet = 0, true
			return nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 32 {
			return errorf(adbc.StatusInvalidArgument, "invalid %s %q (want auto or 1 through 32)", key, value)
		}
		d.queryWorkers, d.queryWorkersSet = n, true
	case OptionStringHashBatchReads:
		if value != "true" && value != "false" {
			return errorf(adbc.StatusInvalidArgument, "hash_batch_reads must be true or false")
		}
		d.hashBatchReadsDisabled = value == "false"
	case OptionStringAggregatePushdown:
		if err := validatePushdown(value); err != nil {
			return err
		}
		d.pushdown = value
	case OptionStringTLSCAFile:
		d.tlsCAFile = value
	case OptionStringArrowInsertBatchRows:
		n, err := parseArrowInsertBatchRows(value)
		if err != nil {
			return err
		}
		d.arrowInsertBatchRows = n
	case OptionStringCluster:
		switch value {
		case "auto", "true", "false":
			d.cluster = value
		default:
			return errorf(adbc.StatusInvalidArgument, "invalid %s %q (want auto, true or false)", key, value)
		}
	case OptionStringRenameRekey:
		rekey, err := parseRenameRekey(value)
		if err != nil {
			return err
		}
		d.rekey = rekey
	case OptionStringUnconstrainedNumeric:
		t, err := parseUnconstrainedNumeric(value)
		if err != nil {
			return err
		}
		d.numericResult = t
	case OptionStringExecutionDiagnosticsFile:
		if err := checkDiagnosticsDirectory(key, value); err != nil {
			return err
		}
		d.diagnosticsDir = value
	case OptionIntExecutionDiagnosticsStages, OptionStringExecutionHeapProfileDir:
		_, err := d.diagOpts.set(key, value)
		return err
	case OptionStringStreamResults, OptionIntStreamBatchRows, OptionIntStreamBatchBytes:
		return d.stream.set(key, value)
	case OptionStringStatementTimeout:
		t, err := parseTimeout(key, value)
		if err != nil {
			return err
		}
		d.statementTimeout = &t
	case OptionStringReadTimeout, OptionStringWriteTimeout:
		t, err := parseTimeout(key, value)
		if err != nil {
			return err
		}
		if key == OptionStringReadTimeout {
			d.timeouts.read = &t
		} else {
			d.timeouts.write = &t
		}
	case OptionStringTimeZone:
		tz, err := timeZoneParam(value)
		if err != nil {
			return err
		}
		d.timeZone = tz
	default:
		return d.DatabaseImplBase.SetOption(ctx, key, value)
	}
	return nil
}

// newSession is a new connection's settings.
func (d *databaseImpl) newSession() *session {
	s := newSession(d.schema)
	s.defaultStatementTimeout = d.statementTimeout
	if d.timeZone.text != "" {
		s.defaultZone = d.timeZone
	}
	return s
}

func (d *databaseImpl) SetOptions(ctx context.Context, options map[string]string) error {
	for k, v := range options {
		if err := d.SetOption(ctx, k, v); err != nil {
			return err
		}
	}
	return nil
}

// flexQueryWorkers is the parallel reader count in Flex mode. Flex reads
// every row HASH from the server, so its readers mostly wait on replies,
// and a pool sized to the client's CPUs leaves the shard idle.
const flexQueryWorkers = 32

// connectionQueryWorkers is the query_workers value new connections start
// with: an explicit option, else flexQueryWorkers in Flex mode, else auto.
func (d *databaseImpl) connectionQueryWorkers(flex bool) int {
	if flex && !d.queryWorkersSet {
		return flexQueryWorkers
	}
	return d.queryWorkers
}

// applyFlexWorkers sizes the shared worker budget for Flex on the first
// Flex-mode connection, unless query_worker_budget was set explicitly. It
// uses the same fixed budget as an explicit option, so no CPU-based tuning
// applies.
func (d *databaseImpl) applyFlexWorkers(flex bool) {
	if !flex || d.workerBudgetSet {
		return
	}
	d.flexWorkers.Do(func() {
		_ = d.workerBudget.configure(strconv.Itoa(flexQueryWorkers))
	})
}

// ADBC clients may set options after database creation (including through the C
// ABI). Recompute only implicit defaults, independent of option setting order.
func (d *databaseImpl) resolveOwnershipDefaults() {
	if !d.liveTablesExplicit {
		d.liveTables = !d.readerOnly
	}
	if !d.schemaOwnershipExplicit {
		d.schemaOwnershipLive = d.liveTables && !d.readerOnly
	}
	if !d.schemaExplicit {
		d.schema = liveSchema
		if d.foreignIndexesMode == "unmanaged" {
			d.schema = unmanagedSchema
		} else if !d.schemaOwnershipLive {
			d.schema = managedSchema
		}
	}
}
