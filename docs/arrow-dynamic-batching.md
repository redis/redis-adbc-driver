# Dynamic Arrow source batching

The Arrow backend's packed and typed source HASH writers query
`ARROW.LIMITS <destination-key>` before each request. This applies to eligible
live/unmanaged Arrow appends and source writes using `ARROW.HSET`,
`ARROW.HSET.IF`, `ARROW.HSET.TYPED` or `ARROW.HSET.TYPED.IF`. It preserves their
existing eligibility, preflight validation, live registration guards, collision
behavior and acknowledged-prefix reporting.

## Selecting a batch

`adbc.redis.arrow_insert_batch_rows` is a database/connection option accepting
`auto` or 1..16384. In fastest, `auto` follows the discovered shard row ceiling
up to the driver hard ceiling of 16,384; standard retains its 128-row automatic
preference.
An explicit value supplies a smaller or larger preference within that ceiling.
To retain the former fastest 4,096-row preference when an operator raises module
limits, set `adbc.redis.arrow_insert_batch_rows=4096` explicitly. The default
module configuration still yields the former size without changing this option.
Typed transport remains a fastest optimization; standard uses the prior packed
transport.

For each request, the driver reads version-1 JSON metadata from the same routed
client context used for its first destination key. Effective rows are:

```text
min(driver preference,
    hash-insert-max-rows,
    floor(bulk-max-array-values / transported field count))
```

The encoded payload, destination key bytes and optional registration guard data
must also fit `bulk-request-max-bytes`. Typed encoding splits locally by halving
when it does not fit; packed encoding accumulates only complete rows that fit.
Both query limits again before the next batch. Settings are not cached across
shards or frozen for an entire input record.

The companion module's defaults for these paths are 4096 rows, 8 MiB of request
data and 1,048,576 values, with a structural ceiling of 128 transported fields.
For 4096 × 105 fields, the value budget fits. Encoded size still matters: packed
text representing large integers can require more bytes than typed transport.
The row ceiling alone does not promise that every 4096-row input fits one request.
These are admission limits, not an automatic estimate of safe latency or a new
benchmark result.

Eligible live and unmanaged **typed ingestion in fastest** selects its source/preflight
window from the current shard row/value budgets, capped at 16,384 input rows,
before allocating key/preflight state. For smaller budgets/preferences, retain
the established minimum **key-preflight fence of 4,096 rows** (or remaining input
when fewer rows remain),
preserving early duplicate/invalid-row detection and typed single-row tails.
Actual writes always respect the smaller freshly discovered budgets. Arrow
slices retain their original typed buffers: no generic row image is materialized for that larger window. The same
freshly discovered budget governs its first submitted command; every later
command discovers again and can shrink or grow within the current preflight
fence. The next source window can grow to the newly discovered ceiling; requests
do not cross an already validated window boundary. Byte accounting can split that
window further. A 16,384-row preference (or fastest auto) can therefore send a
16,384-row command when the input, module and all budgets fit. For the companion
module's default 4,096-row ceiling, fastest auto still sends at most 4,096 rows.

Generic conversion, unsupported typed layouts, standard transport and managed
publication retain their 4,096-row conversion windows. A confirmed typed refusal
can fall back only for an unacknowledged tail, converted in those same bounded
windows. Live registration guards, collision preflight and positive-prefix
reporting remain in force. A larger eligible source/preflight window checks that
larger window before its first write: this is not an all-input transaction or a
promise of 16,384 rows for records that exceed byte/value budgets.

The module's 16-MiB request / 2,097,152-value configuration can accommodate the
bounded 16,384 × 105 Int64 profile. This is a batching contract, not a new
throughput claim; historical benchmark settings and measurements remain unchanged.

Only insert-related metadata is used here. Other fields in the module's reply
are tolerated. This change does not dynamically resize HASH read, Search or
segment operators, change their existing work limits, or change managed row-image
publication and its recovery protocol.

## Module configuration and ACLs

Deploy the companion module with `ARROW.LIMITS` and matching Redis Software
command-routing metadata. The command declares its one routing key, which need
not exist. A cluster-aware route selects the owning shard; configure shards
consistently unless different admission budgets are intentional. Grant the
application `+arrow.limits` and access to its source routing keys, in addition to
existing write/guard permissions. Discovery itself needs no CONFIG permission.

Administrators can override module settings at startup or live. For example,
on the owning Redis process:

```text
CONFIG SET arrow.hash-insert-max-rows 4096
CONFIG SET arrow.bulk-request-max-bytes 8388608
CONFIG SET arrow.bulk-max-array-values 1048576
ARROW.LIMITS application:{tenant42}:next
```

Software administrators must apply configuration through the supported database
or shard configuration mechanism; a data proxy need not permit CONFIG. Values
are explicit settings of each process. They are not inferred from free memory,
load, QPF or network conditions. Operational changes must also be reflected in
startup configuration if they should survive restart.

## Errors and deployment order

Selected module source writes require discovery even for small explicit batch
preferences. There is no older-module or discovery-ACL fallback to 128 rows.
Unknown/denied discovery, transport failure, malformed JSON, unsupported metadata
version or out-of-range limits stops the operation. The driver accepts extra JSON
fields, bounds metadata to 64 KiB after receipt, and validates the consumed limits
against the supported protocol ranges. A value budget unable to fit one source
row is an explicit error.

Deploy the module at its existing defaults with matching Software routing metadata,
grant discovery permission, then deploy this driver before advertising a row
ceiling above 8192. Older driver versions reject that metadata even for small
writes. The module remains authoritative and validates each
submitted request. Configuration can change between discovery and submission;
a resulting refusal stops rather than automatically retrying. Previously
acknowledged rows remain counted. An uncertain write can have applied rows that
are not included in that count; reconcile its source keys before application-level
retry. Inputs and uncertain mutations are never replayed by the driver.

## Validation

`go/arrow_dynamic_limits_integration_test.go` exercises both typed and packed
paths on an isolated Redis Software fixture with TLS, authenticated RESP3 and
verified active 4x QPF. It checks complete native HASH values for 4096 × 105
columns, exact integers above 2^53, NUL-containing strings, live row/byte/value
reductions, injected discovery denial/lost replies, a reduction after discovery,
and uncertain write replies. It verifies acknowledged prefixes and absent tails.
Unit tests cover metadata shape/ranges, discovery errors, small preferences and
independent command capability positions.

To run locally, provide a directory containing the companion module's Linux
`redis-arrow.zip` and `redis-arrow.config.json`, built for the fixture's
architecture. Select a dedicated Compose project and free ports in a concurrent
checkout, then run from `go/`:

```sh
export SOFTWARE_ARROW_MODULE_DIR=/absolute/path/to/module-package
export COMPOSE_PROJECT_NAME=adbc-arrow-dynamic
export SOFTWARE_API_PORT=29444 SOFTWARE_DB_PORT=16392 SOFTWARE_SHARDS=1
bash software-setup.sh --exec bash -c '
  export REDIS_SNAPSHOT_URI="$REDIS_URI" REDIS_ARROW_BATCH_TEST=1 REDIS_PACKED_HASH_TEST=1 REDIS_ARROW_THREE_TEST=1
  go test -race -count=1 -p 1 -timeout=15m -v \
    -run "^(TestArrowDynamicSourceLimits|TestArrowInsertBatch.*|TestPackedHashInsertGuardAndPartialAcknowledgments|TestArrowThreeTypedDriverOutcomes|TestArrowThreeUnmanagedTyped)$" .
'
docker compose down
```

The [focused CI workflow](../.github/workflows/arrow-batching.yml) pins the
companion module revision and uses a dedicated read-only module deploy key stored as
`ARROW_MODULE_READ_SSH_KEY`.
Fork pull requests cannot run that job without the credential. Internal module
source/build layers are not exported to public caches/artifacts and source is
removed before running driver tests. General driver unit/compatibility checks
remain in their existing workflows.

```mermaid
flowchart TD
    Next["Remaining source Arrow rows"] --> Discover["ARROW.LIMITS on first destination key's shard; bound typed window"]
    Discover --> Validate{"Valid version-1 metadata?"}
    Validate -->|no| Stop["Stop; report acknowledged prefix"]
    Validate -->|yes| Fit["Fit preference, row ceiling, values and encoded bytes"]
    Fit --> Send["Send packed or typed HASH write once"]
    Send -->|acknowledged| More{"More source rows?"}
    More -->|yes| Next
    More -->|no| Done["Return acknowledged count"]
    Send -->|"error or uncertain reply"| Stop
```

## Resource diagnostics

Executions with diagnostics enabled also record the postings-memory and worker-queue
settings returned by existing source-insert discovery calls. See
[Arrow module resource settings](execution-diagnostics.md#arrow-module-resource-settings)
for the JSON fields, units, observation scope and refresh behavior. The driver
uses these values for diagnostics only; module-side allocation and admission
enforcement remains authoritative.
