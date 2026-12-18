# macOS evidence upload contract

Attempt the evidence upload when the fixture helper is present, including after a test failure while the job is active. If the first upload fails, retry once with the same artifact name and file list. Allow replacement in case the first upload created an artifact before failing. Each attempt has a three-minute timeout. A failed retry fails the job, and test failures still fail the job independently of the upload outcome.

See the [incident](intent.md) and [verification plan](plan.md).
