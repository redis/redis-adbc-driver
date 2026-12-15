# Contract

See [intent](intent.md) and [plan](plan.md).

- Pin pulled driver `dd9b1364fb23b4a295d14a2e02bffd45261c1fc8` and module
  `91af36704b257a981a408c501f4b9647f63d3645`; build unmodified merged sources.
- Use two fresh task-exclusive m7g.2xlarge instances, one engine per host, matching
  encrypted 100-GiB gp3 roots and CPU/memory limits. Verify current private naming
  and ownership-tagging policy before provisioning; creation-tag instances,
  roots and interfaces. Preserve private policy timestamp and approval records.
- Redis Software RAM only, verified active 4× QPF/six Search workers/mnp32,
  one primary/no replica, noeviction, 4-GiB database and AOF always. Configure with
  `make -C go redis-up`; verify native appendonly/appendfsync. PostgreSQL logged
  tables, fsync/full_page_writes/synchronous_commit on, no replica. Both use
  certificate/hostname-verified TLS over localhost/Docker published ports.
- Use identical 10,000-row/105-field deterministic typed data, unique derived
  keys, all public fields indexed before timing (PostgreSQL primary key plus
  104 B-trees; Redis key dictionary plus Search NUMERIC/TAG). Describe physical
  indexing and transaction semantics that cannot be made equivalent.
- Compare typed text/binary PostgreSQL COPY with merged fastest Arrow/native
  live ADBC append and typed pipelined HSET with/without MULTI/EXEC. API group
  sizes 128/1,000/10,000, one discarded warmup and seven measured trials each.
- Generate typed inputs and bind statements before timing. Persistent clients;
  time client serialization/submission through durable acknowledgment. Separately
  report index visibility plus an independent count. Exclude DDL/setup, connections,
  input construction/binding and exact independent validation consistently.
- Verify every stored field after every trial, retain failures and all samples,
  record source/artifact/loaded-module hashes and actual execution paths. No
  uncertain write replay. No ClickBench, Flex or production capacity claim.
- Publish sanitized results and README, then terminate both instances and verify
  deletion of roots/interfaces. Keep operational IDs, owner values, credentials,
  licenses and internal module source private; record aggregate compute estimate.
