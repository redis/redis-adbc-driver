# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex.go`: `flexProbeName`, `flexProbePermissionLua`, and the check in
  `detectSearchOnFlex`; `configureSearch` uses the shared name.
- `go/redis_functions_manifest.go`: regenerated (`go generate .`).
- `go/redis_functions_readonly_test.go`: the function is an audited read-only
  entry point.
- `go/flex_detect_test.go`: the scripted hook answers values as well as
  errors; every case starts with the check; new cases for a denied check, a
  refused check, a transport error and a non-integer reply.
- `go/flex_detect_integration_test.go`: probe listing covers both namespaces;
  new `TestACLFlexDetection`.
- `docs/redis-flex-stopgap.md`: permissions for detection.
- `docs/sdlc/changes/flex-auto-detect/spec.md`: a pointer to this record.

## Order

1. Reproduce the darwin-arm64 failures on a local TLS Redis Open Source 8.6.2
   fixture (`scripts/start_partition_tls.sh`).
2. Change detection, regenerate the manifest, update the unit tests.
3. Add `TestACLFlexDetection`; check that it fails on the old detection code.
4. Run the ACL and Flex tests on Open Source, the detection tests on the
   Software Flex and RAM test databases, then the full suite on Open Source.
5. Static checks; commit to #788.
