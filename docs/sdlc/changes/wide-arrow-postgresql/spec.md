# Measurement contract

Use the unchanged December 8 deterministic generator: 100,000 rows and 105 columns, including signed integers, text, dates and microsecond timestamps. Both engines execute the same explicit-column SELECT and produce typed Arrow IPC. Check every field type and every value, preserving row multiplicity; SQL result order is unspecified.

On two dedicated m7g.2xlarge EC2 hosts, run both engines with one client, one warmup and six measured full exports each. Alternate engine order. Include fresh spawned worker startup/imports, source schema read, connection setup, execute, complete Arrow fetch, output IPC and shutdown. Exclude fixture creation/loading and independent validation. Keep failed trials visible and never retry a failed timed trial. PostgreSQL uses ADBC; Redis explicitly selects the Arrow backend and must report positive Arrow IPC bytes/wire batches.

Redis Software RAM requires effective active 4x QPF, six Search workers, mnp routing and 32 connections, checked before every trial and after completion. Use Linux clients in the servers' shared network namespace. Record actual versions, build hashes, source revisions, CPU/memory limits and transport differences. Keep server/client CPU allocations separate. Existing README EC2 results are historical and are not matched controls for these new hosts.

See [intent](intent.md) and [plan](plan.md).

## Optimization investigation

The first driver experiment kept wide projections on the existing direct columnar path instead of row lookahead. It passed focused correctness checks but regressed complete exports from about 6.3 to about 7.6 seconds and is rejected. Preserve its exact patch, regression and measurements as experimental evidence; do not ship its path-selection requirement.

Client CPU profiling and native command statistics identify substantial server HASH-read work. The module's direct reader currently accepts at most 12 fields. Test a bounded wide reader that retains the full native HMGET command/key ACL check, keeps one synchronous key handle, and reads fields in variadic chunks of at most 12 up to the existing 512-field protocol ceiling. Preserve missing/binary/empty values, wrong-type fallback and owned-string cleanup. New wide reads must not enter the narrow predicate-first representation.

The user requested `git pull`; the driver checkout fast-forwarded to `3538ccb4a` and the module experiment rebased to `d109dfbea6a12ff922a21add87cf27754fa74e1a`. Earlier measurements retain their original revisions. New measurements use fresh deterministic fixtures on the same two dedicated hosts and must record their actual module patch and binary hashes. Also capture PostgreSQL EXPLAIN ANALYZE, buffers and binary serialization diagnostics after export timing.

The chunked reader was measured and rejected as insufficient. The retained module candidate scans dense hashes once with per-request field bindings, resolves missing slots through bounded HashGet, and falls back for sparse/expiring hashes or unavailable optional APIs. Same-binary/data direct-reader on/off controls isolate this change. Full ACL, binary/NULL, expiration and 512-field coverage passed on both verified Software hosts.
