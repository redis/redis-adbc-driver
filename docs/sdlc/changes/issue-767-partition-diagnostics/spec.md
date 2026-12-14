# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md). User-facing description: [execution diagnostics](../../../execution-diagnostics.md#database-and-connection-option).

**The slot** (`go/partition_diagnostics.go`):
- **Creating it.** `withDiagnosticsSlot(ctx, path, cfg, phase)` puts a slot for one execution file in the context. With an empty path there is no slot, and nothing below does anything.
- **Adopting it.** `adoptDiagnostics(ctx, e)`, called where each path creates its executor, starts the sampler on that executor on first use (`startDiagnosticsStatus`), so scan counters reach the file. A later executor of the same execution shares it. It returns a context carrying the diagnostics for the Redis wait timers, and the connection's byte and command counters follow its active-diagnostics pointer, as for statements.
- **Ending it.**
  - `end(status)` writes the final status once.
  - A slot that no executor adopted, because the execution failed before planning, still writes one file with that status.
  - `endWith(err)` maps to `execute_returned` or `execute_failed`.

**Planning** (`ExecutePartitions`, after the cached incremental return):
- The path is `statementDiagnosticsPath`: the statement's value, else a new file in the connection's directory. The phase is `partition_planning`.
- The body moved unchanged into `planPartitions`, and the slot ends with its error.
- Adopting executors: `executePartitions`, `executeLiveHashPartitions`, `executeUnmanagedPartitions` and `executeRetainedPartitions`, the last through `newRetainedExecutor`'s planner.

**Reads** (`ReadPartition`):
- The path is `connectionDiagnosticsPath`: a new file in the reading connection's directory (created 0700), else none. A read has no statement. The phase is `partition_read`.
- Adopting executors: the managed path (direct IDs, snapshot and range readers), the retained path (versions 2 and 4, with a bare executor for counters), and `readUnmanagedPartition` (version 5) and `readLiveHashPartition` (version 6).
- The defer is registered after the transport's, so it runs first and sees the final reader:
  - a failure, or no reader, ends `execute_failed`;
  - a reader registers `transport.onEnd`;
  - with no transport of its own (a nested execution), the read ends `execute_returned`.

**The transport** (`go/transport.go`):
- `finish()` is now `finishWith(nil)`. `finishWith(err)` runs the `onEnd` hooks synchronously inside its once-only block, after removing the execution and before closing `done`.
- `onEnd(hook)` registers a hook, or runs it at once with nil if the transport has already finished.
- `streamReader.closeLocked` and `retainedReader.closeLocked` call `finishWith(r.err)`: they hold the reader lock and pass the error they closed with, which is nil at the stream's end.
- The partition hook ends the slot `stream_failed` when that error is non-nil, else `stream_closed`. A reader type the transport does not track finishes at once, so its file ends when `ReadPartition` returns.

**Unchanged:** reader close order, cursor and snapshot-pin cleanup, cancellation, Arrow ownership, the transport's own finish work, the statement diagnostics path, and the diagnostics format, version 1.

**Limitation, documented.** A reader that is never released keeps its sampler running, as it keeps its other resources.
