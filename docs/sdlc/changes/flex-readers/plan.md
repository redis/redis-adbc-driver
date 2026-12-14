# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex.go`: `flexCapabilityPermissionLua`; `configureSearch` checks first,
  reports whether the probe ran, and moves the probe to
  `probeFlexCapabilities`; `flexTableRequired` builds the refusal.
- `go/store.go`: the `flexUndecided` field; `hydrateTableMetadata` uses the new
  refusal.
- `go/database.go`: `resolveFlex` sets `flexUndecided` after an inconclusive
  detection; connection setup ignores `probed`.
- `go/partition_retained_execution.go`: retained executors copy
  `flexUndecided` with `flex`.
- `go/unmanaged.go`: unmanaged adoption's checklist reports a skipped probe.
- `go/redis_functions_manifest.go`: regenerated (`go generate .`).
- `go/redis_functions_readonly_test.go`: the function is an audited read-only
  entry point.
- `go/flex_detect_test.go`: `TestFlexCapabilityPermission` and
  `TestFlexTableRequired`.
- `go/flex_mode_test.go`: `TestFlexRejectsUnsupportedCapabilities` answers
  the check first.
- `go/flex_integration_test.go`: `TestFlexProbeNoMetadata` checks that a
  full-access user runs the probe.
- `go/flex_detect_integration_test.go`: `TestACLFlexReadOnlyUser` and
  `TestACLFlexCapabilityProbe`.
- `docs/redis-flex.md`: permissions for Flex mode.
- `docs/sdlc/changes/flex-detect-acl/spec.md`: a pointer to this record.

## Order

1. Add `TestACLFlexReadOnlyUser`; check that it fails on a local TLS Redis Open
   Source 8.6.2 fixture (`scripts/start_partition_tls.sh`).
2. Add the check, regenerate the manifest, fix the refusal, update the unit
   tests.
3. Run the ACL and Flex tests, then the full suite, on Open Source; the Flex
   tests and the full suite on the Software Flex test database; the full suite
   on the Software RAM test database.
4. Static checks; open a PR against main. After #792, which renamed the Flex
   doc to `docs/redis-flex.md` and the test file to `go/flex_mode_test.go`,
   merge main and rerun the static checks, the unit-only pass and the focused
   Flex tests.
