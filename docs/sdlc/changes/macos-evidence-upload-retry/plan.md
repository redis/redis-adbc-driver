# Verification plan

Update the macOS evidence upload in `release.yml`. Verify the workflow with `actionlint` and review the step conditions for a successful upload, a recovered upload, a failed retry, a preexisting test failure and cancellation.

Local `actionlint` and `git diff --check` passed. The PR release run checks the normal upload and packaging path. The previous nightly was rerun separately to check whether the service error clears on the original workflow.

See the [incident](intent.md) and [upload contract](spec.md).
