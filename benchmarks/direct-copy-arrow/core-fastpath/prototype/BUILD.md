# Redis 8.8 native wide HASH prototype

The base is public Redis 8.8.0 at `5a693aaed0842c4eef21c706b79fa49938ca9f6c`.
The candidate is `1579c1a8b3d7ea963ad2c09d9adfa3802a440a5e`.
The [compressed Git patch](redis-core-hset.patch.gz) contains the source change
and the two native regression cases. From the baseline Redis checkout, apply it
with `gzip -dc /path/to/redis-core-hset.patch.gz | git am`.

Both binaries were built in the same Linux ARM64 Debian trixie-slim compiler
container, using GCC 14.2.0 (Debian 14.2.0-19). The baseline was built from
an archive of the base commit using the following commands:

```sh
make -C src distclean
make -C src -j6 BUILD_TLS=yes MALLOC=jemalloc BUILD_WITH_MODULES=no \
  REDIS_CFLAGS=-fno-lto redis-server redis-cli
install -s src/redis-server /output/redis-server-baseline
install -s src/redis-cli /output/redis-cli
```

The candidate build replaced `src/t_hash.c` with the patched version and
reran the same make invocation for `redis-server` in the same tree.
The candidate's Tcl tests were then copied into that tree and
`./runtest --single unit/type/hash` passed. The stripped binaries are
identified by [binary SHA-256 values](binary-sha256.txt).

The pinned ARM64 runtime is official Redis
`redis@sha256:60e8bb8da065f2d1939331f0b85a129fa1cc081dd76ab5c0defb42eb1108076d`.
Its bundled Redis Query Engine module is
`/usr/local/lib/redis/modules/redisearch.so`. Both native server binaries
also loaded the same Arrow module built from project main
`130d2dd2c91d91512d1074e4ef6a0a6edc861960`.
This is an Open Source Redis core experiment.

The candidate retains the Redis HASH layout. The new path applies native
encoding thresholds, verifies distinct fields, and appends all field-value
pairs to the new compact listpack in one batch. It bounds scratch memory to
16–128 fields and payloads of up to 1 MiB. Redis executes its existing
post-write reply, notifications, accounting, invalidation, and command
propagation code. The same command continues to handle existing HASHes,
duplicate fields, and hashtable storage through its ordinary insertion path.
