# Native HASH creation contract

The Redis Open Source 8.8.0 prototype accelerates native HSET for a new
compact HASH with 16–128 distinct fields and at most 1 MiB of field and value
bytes. Redis applies its existing thresholds before selecting the new path.
Existing HASHes, duplicate fields and hashtable writes use ordinary insertion.
Replies, notifications, accounting and propagation retain the native code paths.
The Arrow module calls the existing HSET command.

Both benchmark builds use matching Arrow and Search modules, AOF always,
one direct loopback shard, stable dynamic request limits and the same
10,000-row fixture. GET pressure and quiet loads run in separate cases.
Stock Redis Software compatibility is a separate control.

[Intent](intent.md) · [Verification](plan.md)
