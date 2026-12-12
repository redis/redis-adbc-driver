# Implementation and verification

- Reuse the segment reducer and declare the new command in the module and the
  Redis Software package. Confirm Software can route the command to its page
  keys.
- Detect the optional capability during driver initialization. Reuse the
  normal IPC decode, fixed-point merge, and pin checks. Report successful
  calls in `managed_segment_fact_reductions`.
- Compare the same SQL with the optional command enabled and disabled on
  Redis Software with verified 4× QPF. Check exact decimal sums, NULL
  inputs, NULL groups, and command selection.
- Compare one and two command exchanges on the same warm projection. Keep the
  timings scoped to the measured requests and report any suite-level changes
  only after a full benchmark rerun.

See [intent](intent.md) and [specification](spec.md).
