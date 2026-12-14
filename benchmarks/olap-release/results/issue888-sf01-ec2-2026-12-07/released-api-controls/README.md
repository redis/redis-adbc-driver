# Exploratory released-API controls

These actual-TCP controls ran locally on Apple M4, macOS ARM64, Go 1.27.4,
with three 300-ms benchmark repetitions. They compare the existing
`BenchmarkManagedReplyTransport` whole-frame `raw` and cursor-owned
`stream-retain16MiB` methods on released go-redis v9.24.0 and v9.24.1.
They are exploratory controls before the final candidate freeze, not native
Redis/Arrow timings or the source-pinned EC2 transport study. Local CPU load
was uncontrolled; timing differences do not establish statistical significance.

| Released client | 10,000-row case | Raw median B/op | Streaming median B/op | Raw objects/op | Streaming objects/op |
|---|---|---:|---:|---:|---:|
| v9.24.0 | 3 columns | 12,877,882 | 6,511,602 | 100,055 | 180,023 |
| v9.24.1 | 3 columns | 12,877,867 | 6,511,601 | 100,055 | 180,023 |
| v9.24.0 | 16 columns | 50,220,618 | 26,735,502 | 380,061 | 720,024 |
| v9.24.1 | 16 columns | 50,220,625 | 26,735,482 | 380,061 | 720,024 |

The released whole-frame API uses fewer objects but roughly twice the allocated
bytes for these ordinary pages. The v9.24.1 whole-frame growth changes do not
remove that tradeoff. This motivated fixing the streaming helper rather than
switching to RawCmd. Exact trials are preserved in
[v9.24.0 output](go-redis-v9.24.0.txt) and [v9.24.1 output](go-redis-v9.24.1.txt).
Their frames are those of the existing benchmark, distinct from the new
six-case binary-value EC2 controls; do not compare absolute values across them.

Reproduce each released version in an isolated checkout/worktree with that
exact dependency and the same benchmark source:

```sh
cd go
env -u REDIS_URI go test -count=3 -p 1 -run '^$' \
  -bench '^BenchmarkManagedReplyTransport/rows=10000/columns=(3|16)/(raw|stream-retain16MiB)$' \
  -benchtime=300ms -benchmem .
```

Use frozen pre-upgrade source `48a639b6` for v9.24.0 and the dependency-only
control `1564f8ed` for v9.24.1. The old benchmark's frame/decoder method is
unchanged in those sources. Keep output from other environments separately
labeled. The parent study's later Linux transport and complete-query timings
remain the primary experimental evidence.
