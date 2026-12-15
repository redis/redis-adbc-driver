# Plan and verification

Date: 2026-12-15. Source: PR `3393ac1d` and main `d639d9fc`. Status: validation in progress.
[Intent](intent.md) · [Specification](spec.md)

1. Merge main into the PR and retain all three optional capabilities.
2. Append composite counts after main's existing commands and update inventory assertions.
3. Extend the independent capability matrix to all eight combinations, with
   empty, truncated and complete replies. Retain the projection prerequisite matrix.
4. Run focused tests, the full sequential unit suite, vet and formatting checks.
5. Push the merge to the existing PR branch to trigger current Software CI.

Focused `env -u REDIS_URI go test -count=1 -p 1 -run
'TestArrowModule|TestArrowNativeCompositeIntermediate$' .` passed. Full unit
and vet results are pending. Local unit tests do not establish live Software
compatibility; Redis-dependent tests skip without REDIS_URI. The externally
gated native composite integration test also requires a supporting Arrow module.
No benchmarks were rerun or historical evidence relabeled.
