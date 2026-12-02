# Plan

2026-12-02 (base #768's head `560643ff`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Map the paths.** Find the partition entry points, where each path creates its executor, and how the reader close paths finish the execution transport.
2. **Test first.** Write `TestPartitionExecutionDiagnostics` (`go/partition_diagnostics_integration_test.go`) and confirm it fails on #768. It covers:
   - one planning file;
   - one `stream_closed` file per partition read, with processed rows summing to the table;
   - early close;
   - a cancelled stream (`stream_failed`);
   - a read that fails before streaming (`execute_failed`);
   - a statement's exact planning path;
   - no files without a directory.
3. **Fix.**
   - Split `startDiagnosticsStatus` out of `startDiagnostics`.
   - Add the slot, and adopt it at each executor.
   - Add `executionTransport.onEnd` and `finishWith`, and pass `r.err` from the two reader close paths.
4. **Docs.** Update `docs/execution-diagnostics.md`.
5. **Verify.**
   - Run on the dedicated Flex test database and on a RAM companion database (verified 4x QPF, the retained-control declaration after the same API checks as `go/software-setup.sh`): the partition, retained, stream, live-hash, unmanaged, layout and diagnostics suites.
   - Run the unit-only pass.
   - Run a DuckDB `READ_ONLY` attachment with this change's library against the TPC-DS SF1 Flex database.
