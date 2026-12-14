# Upstream raw-streaming contribution

The implementation is proposed in [go-redis #4512](https://github.com/redis/go-redis/pull/4512).
It replaces per-bulk `io.CopyN` helper allocation with bounded windows from the
existing reader buffer. Public commands, hooks and NoRetry are unchanged.
The [production patch](streaming-reader.patch) is saved for reproduction,
with its base/commit/file hashes in [provenance](provenance.json). Upstream tests
and the standalone TCP benchmark are retained in that contribution commit.
See the [go-redis license](../licenses/go-redis-LICENSE.txt).

The driver candidate is experimental and uses an exact temporary dependency
replacement because neither public-proxy nor direct canonical-module lookup
can resolve the unmerged PR-only commit. It must stay draft until the upstream
change is accepted and the replacement is removed. This study does not claim
the patch is part of released go-redis v9.24.1 or an accepted production driver.
There is no vendored dependency or proposed permanent fork.

The saved production patch applies to official v9.24.1. A regression test
reproduces 1,000 allocations for 1,000 bulk values on that release and on the
recorded current master; the patched reader eliminates those per-value helper
allocations. Allocation samples are not latency percentages or peak memory.
Native EC2 timings, strict result validation and instrumented controls are
reported separately in the parent study. No upstream or driver merge has been
performed by this task.
