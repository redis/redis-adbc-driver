# Signal and shutdown contract

See [intent](intent.md) and [plan](plan.md).

Register SIGINT and SIGTERM before invoking the operation, invoke it once, and release the subscription on return. The first signal cancels the context with a signal cause. Allow 30 seconds for operation completion, preserving its returned error alongside the signal diagnostic. Return exit 130 for SIGINT and 143 for SIGTERM. A second signal or grace expiry forces CLI exit with an incomplete-cleanup diagnostic, retaining the first signal's exit status.

Normal results and help retain their existing behavior. No SQL/Arrow input, row mutation, or uncertain operation is replayed. The deadline bounds the CLI wait; it does not promise server cleanup has completed. Existing driver protocols govern partial writes and recovery.

Subprocess tests synchronize over pipes before delivering actual signals, covering graceful cancellation, cleanup completion, retained errors, and repeated SIGINT/SIGTERM. A short injected deadline tests noncooperative cleanup without waiting 30 seconds.
