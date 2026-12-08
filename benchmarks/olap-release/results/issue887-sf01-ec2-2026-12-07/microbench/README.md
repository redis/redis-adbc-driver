# Group-value storage microbenchmark

Source `cdef5bd878c63ee528ab077e6cf6ab6b064bec41`, Go 1.27.4,
Apple M4, macOS ARM64. Run on 2026-12-07 America/Los_Angeles (2026-12-08 UTC).
This synthetic Go benchmark evaluates group expressions and produces the same
owned row-key encoding. It uses no Redis server and is not a native query timing.

```sh
cd go
env -u REDIS_URI go test -count=3 -p 1 -run '^$' \
  -bench '^BenchmarkGroupValueStorage$' -benchtime=500ms -benchmem .
```

[Exact three-repeat output](group-value-storage.txt) compares fresh owning
storage with combiner-style reusable storage. The
[benchmark source](../../../../../go/aggregate_group_values_reuse_test.go)
includes repeated low-cardinality keys, high-cardinality values, zero keys,
multiple expressions and NULL keys. Allocation accounting includes the unchanged
row-key encoding; it does not include a full scan, aggregate or Arrow fetch.

| Case | Owning B/op | Reused B/op | Owning objects/op | Reused objects/op |
|---|---:|---:|---:|---:|
| Low cardinality, two keys | 544 | 64 | 9 | 7 |
| High cardinality, two keys | 580 | 100 | 10 | 8 |
| Zero keys | 0 | 0 | 0 | 0 |
| Three expressions | 1216 | 96 | 12 | 9 |
| NULL keys | 538 | 58 | 8 | 6 |

Two keys save 480 allocated bytes and two objects per operation; three
expressions save 1,120 bytes and three objects. Local CPU load was uncontrolled
and overlapped development checks. These elapsed samples do not establish an
EC2 latency improvement, statistical significance, lower peak memory or a
universal speedup. Native suite reports and repeated EC2 profiles determine
the end-to-end result.
