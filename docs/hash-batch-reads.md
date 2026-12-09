# Bounded projected HASH reads

Issue [#871](https://github.com/redis/redis-adbc-driver/issues/871) evaluates a
registered read-only Redis Function for projected managed HASH reads. Set the
database option `adbc.redis.hash_batch_reads=true` before opening a connection
to opt into batching for a controlled comparison. The default `false` retains
per-row HMGET pipelines. The connection
reports the inherited option. Batching is experimental: the EC2 experiment reduced client command counts
but regressed broad query times, so it is not enabled by default.

Eligibility requires an existing published managed snapshot pin, RAM mode and
at least eight keys. Writers, maintenance, unpinned/staging reads, live external
HASHes and Flex keep the existing reader. All admitted canonical physical keys
share the existing `{meta}` Cluster slot, including escaped schema names.
On Software Flex, batching was slower or no faster than per-row reads, both
on a table held in the RAM tier and on one read from flash, so Flex mode keeps
refusing it ([measurement](sdlc/changes/flex-hash-batch-measure/validation.md)).

Each `FCALL_RO` sends projected fields once for up to 128 explicit keys. Requests
have a conservative 64 KiB budget, replies 256 KiB, with at most 128 fields.
Values stay strings or NULL; numeric SQL values never pass through Lua numbers.
The server returns a confirmed prefix when the reply budget is reached. It may
materialize one oversized temporary row before detecting the bound. For a zero
prefix only, the client reads that single row through the original HMGET path,
then continues. Existing oversized values therefore remain readable; the bound
applies to batched replies, not individual legacy rows or total statement memory.

NoRetry commands prevent go-redis pipeline replay. Only direct native top-level
NOPERM for every initial invocation allows native-selector fallback. Inner ACL
errors, mixed results, transport failures, malformed replies and wrapped/joined
errors abort without replay. Existing visibility, pin, row-ID and tombstone checks
remain in their original callers. The function performs no writes and retains
no cursor state; declared keys enforce server ACLs and Cluster routing.

Diagnostics add `redis_pipeline_executions`, `redis_hmget_commands` and
`redis_fcall_ro_commands`. These count client dispatches, excluding commands
inside Lua. They are not packet counts, physical network round trips or Redis
server CPU measurements. Socket byte counters exclude TLS framing and include
concurrent maintenance on the connection.
