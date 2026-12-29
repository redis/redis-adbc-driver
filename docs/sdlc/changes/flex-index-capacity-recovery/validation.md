# Validation

2026-12-28 · Baseline `50d4ed00` · Redis Software 8.8.0, three primary
shards, verified 4× QPF on both backends. The capped Flex database used
256 MiB of RAM.

| Check | RAM | Flex |
| --- | --- | --- |
| Baseline `CREATE TABLE it_cap_replacement (id BIGINT)` with a retired index | Passed | SQLSTATE 53000 at 17 indexes |
| Same statement after the fix | Passed | Passed after releasing the pin. While pinned, the same statement still returned 53000. All filler application indexes survived. |
| Follow-up `ALTER TABLE it_cap_kept ADD COLUMN label VARCHAR DEFAULT 'kept'` | Returned `11, kept` | Returned `11, kept` |
| Go snapshot append and generation-admission regressions | 14 passed, one opt-in benchmark skipped | 15 passed, including the full-cap regression, one opt-in benchmark skipped |
| Full native ADBC after both fixes | 584 passed and three subtests passed | 584 passed and three subtests passed at 4 GiB RAM |

The native ADBC run on Flex with 256 MiB stopped on the first failure. It had
243 passes and three passing subtests before decimal Arrow create-ingest
hit the native write-buffer admission limit at 17 indexes. The same case
passed in isolation on that fixture. The full 4 GiB validation is the parity
check under sufficient Search index capacity.

On the combined change, a clean create-ingest run at 256 MiB passed 17
cases before the string-view case returned 53000. An explicit sweep found
zero eligible generations, and all 17 indexes remained on the server.

The Go unit suite and `go vet ./...` passed. Uncertain append replies and
pinned ownership were checked in the focused Go runs. The capped cases also
passed under the race detector.

See the [intent](intent.md), [specification](spec.md), [plan](plan.md), and
[GitHub issue #862](https://github.com/redis/redis-adbc-driver/issues/862).
