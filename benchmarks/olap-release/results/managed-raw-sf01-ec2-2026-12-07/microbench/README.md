# Synthetic transport and decoding checks

Go 1.27.4, Apple M4, macOS ARM64, 2026-12-07. These use a loopback fake RESP3
peer, not a Redis server or an EC2 product comparison. Each operation consumes
and decodes one complete reply. The [saved benchmark source](../../../../../go/managed_raw_transport_bench_test.go)
contains reproducible 1,000/10,000-row, 3/16-column and retention-policy cases.

The [initial buffered check](transport-1m.txt) used source
`0448ced0047a2fd319384c08e3a59ea0efcf6a50`, with 1,000-row replies. Its conditions
use generic replies, owned `RawCmd`, and the 1-MiB cursor-owned streaming buffer.
Allocated bytes at 16 columns were 3.898 MB, 4.939 MB and 2.519 MB respectively.
This small frame fit the retention policy and did not represent a normal
10,000-row wide page.

The [final retention check](retention-final.txt) uses the benchmark test source
in `2942f9d2ac614a45517fcff6c04d299628d7cf24` and compares explicit 1-MiB and
16-MiB policies in the same binary:

```sh
cd go
env -u REDIS_URI go test -count=1 -p 1 -run '^$' \
  -bench '^BenchmarkManagedReplyTransport/rows=10000/columns=16/stream-retain(1|16)MiB$' \
  -benchtime=1s -benchmem .
```

The 6,140,051-byte frame naturally grew to 10,485,760 bytes of capacity. A 1-MiB
limit discarded it after every page; 16 MiB retained it. Allocated bytes fell
from 46,092,470 to 25,559,296 per operation (44.55%). Allocation counts remain
visible; streaming can allocate more small objects than `RawCmd` even when its
allocated-byte total is smaller.

Local load was uncontrolled and overlapped development checks. Do not use these
elapsed values to predict EC2 query latency or as randomized statistical
evidence. Native query reports and repeated EC2 profiles determine the measured
end-to-end tradeoffs.
