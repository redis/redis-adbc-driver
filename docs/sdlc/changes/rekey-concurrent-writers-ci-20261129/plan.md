# Plan

[Intent](intent.md), [specification](spec.md), [validation](validation.md).

1. Read the failed hosted job log for the assertion and line.
2. Instrument the wait locally to record segments, compaction phase and writer
   pins at the moment it succeeds.
3. Add the `no_compaction_in_flight` subtest and confirm that it fails with
   the hosted message before the helper changes.
4. Recognize the paused rekey's catalog admission in `rekeyWriterBackpressure`.
5. Run the focused test 50 times with `-race` on a dedicated, verified Redis
   Software fixture, then open a PR.

Files: `go/rekey_integration_test.go`, this directory.

Implementation and local verification complete; remote CI and human review pending.
