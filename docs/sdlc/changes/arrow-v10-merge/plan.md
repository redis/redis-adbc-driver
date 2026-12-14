# Plan and verification

1. Merge main into PR #1061 and retain both capability fields and probes.
2. Append DATE after the positive commands and update its reply guard.
3. Extend name-based capability regression coverage, format Go files, and run focused tests, unit-only tests and vet.

See [intent](intent.md) and [spec](spec.md). Validation results will be recorded after completion. Redis and external Arrow tests require a verified Redis Software fixture with 4x QPF; no live-server or benchmark result is claimed by this merge repair.
