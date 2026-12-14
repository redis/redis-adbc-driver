# Intent

Requested 2026-12-02 (UTC) by the user ("work on those 2 also", meaning #755 and #756). Base: main `c0cddbae`. Issue: [#755](https://github.com/redis/redis-adbc-driver/issues/755). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **The trace was discarded.** The OLAP harness started engine workers with stdout and stderr sent to `/dev/null` (`benchmarks/olap-release/isolation.py`). A driver crash inside a worker left only the exit status in the record. The Go runtime's fatal error and goroutine trace were lost.
- **The case that showed it.** On 2026-11-30, TPC-DS SF1 Q48's Redis worker exited with SIGABRT (-6) in about one run in four, with no trace. The cause, `fatal error: concurrent map read and map write`, was found only with a locally patched harness that kept stderr. It led to #747 and #748.

Outcome wanted, from #755:
- Capture each worker's stderr to a file.
- Keep it only when the worker fails, and only in the private `failed-artifacts/` area. Stderr can contain SQL literals, so it never goes into public records.
- The failure record names the file and its size. Delete the file on success.

Decision:
- **Head and tail, not a tail.** #755 suggested a bounded tail, for example the last 64 KiB. A Go fatal error prints its cause and the failing goroutine first, so a tail alone can lose the line that found #747. A large stderr therefore keeps its first and last 512 KiB, with the omitted byte count between them.
- **Contents never reach the record.** The record carries the file's name and its total and kept byte counts only.

Scope: harness and documentation. No driver change. The validator already captures its own output.
