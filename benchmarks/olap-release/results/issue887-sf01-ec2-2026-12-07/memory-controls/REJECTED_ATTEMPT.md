# Rejected initial RSS measurement

The first supplemental control completed all 24 fresh-process query executions,
but collection rejected both suites because Linux `getrusage(RUSAGE_SELF)`
maximum RSS was below `/proc/self/status` current RSS in some executions.
For example, a TPC-H Q9 baseline execution reported 873,144,320 bytes from
`getrusage` and 873,410,560 bytes current RSS from process status. KiB-to-byte
conversion was correct; these accounting sources did not provide a consistent
cross-source ordering. The validator was not relaxed to accept this comparison.

The rejected test was saved in support commit `20703948`, SHA-256
`73ea595b46e30db4ea1b485a8a542c0788e58cf5b98e3f35d0bd5d021c444534`. Its raw logs and original metrics are
retained privately. They are excluded from the final validated memory summaries,
not reported as peak-memory evidence.

The corrected method reads current RSS (`VmRSS`) and its high-water mark
(`VmHWM`) from the same process-status snapshot before and after fetching.
It retains `getrusage` maximum RSS as a separately labeled diagnostic, without
assuming cross-source ordering. All 24 executions are repeated with the same
corrected test payload for both frozen production sources. Native benchmark
timings, allocation/CPU profiles, SQL, fixtures and production sources are
unchanged.
