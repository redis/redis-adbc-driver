# Plan and verification

Date: 2026-12-15. Source: PR `3393ac1d` and main `947d110c`. Status: local validation passed; fresh CI required.
[Intent](intent.md) · [Specification](spec.md)

1. Merge main into the PR and retain all seven tail capabilities.
2. Append composite counts after main's existing commands and update inventory assertions.
3. Extend the independent capability matrix to all 128 combinations, with
   empty, truncated and complete replies. Retain the projection prerequisite matrix.
4. Run focused tests, the full sequential unit suite, vet and formatting checks.
5. Push the merge to the existing PR branch to trigger current Software CI.

The initial merge of main `d639d9fc` passed the full sequential unit suite
(root 49.750 seconds, all subpackages), vet and focused tests. Main then
advanced to `947d110c` during validation, adding four more capabilities;
the final inventory and matrix retain those commands as well.

Focused `env -u REDIS_URI go test -count=1 -p 1 -run
'TestArrowModule|TestArrowNativeCompositeIntermediate$' .` passed on the initial
merge. Final `env -u REDIS_URI go test -count=1 -p 1 ./...` passed (root
49.844 seconds and every subpackage), as did `go vet ./...`, gofmt and
diff checks against main `947d110c`. Local unit tests do not establish live Software
compatibility; Redis-dependent tests skip without REDIS_URI. The externally
gated native composite integration test also requires a supporting Arrow module.
No benchmarks were rerun or historical evidence relabeled.
