# Implementation plan

1. Add bounded module commands for managed projections and complete
   application-owned HASH reads, and extend the Software fixture setup.
2. Route SQL payload reads through the existing direct RESP3 connection pool.
   Retain existing visibility, residual filters, and SQL execution.
3. Compare native and module-backed SQL results on a disposable module-enabled
   Redis Software fixture. Check key order, binary values, empty values,
   NULLs, updated and deleted rows, and source HASH ownership.
4. Use three independently bootstrapped EC2 hosts. Record and validate
   module page use per execution, collect suite outcomes, and terminate
   owned resources.

See [intent](intent.md) and [specification](spec.md).
