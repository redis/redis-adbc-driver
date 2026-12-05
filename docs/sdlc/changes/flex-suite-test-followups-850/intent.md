# Intent

2026-12-04 (US Pacific). Base: `main` `1b995195` (#850 merged). Requestor:
Albert Wong, through a coordinating Claude session. Author: Claude. Status:
implemented and validated on local Docker fixtures; human review pending. See
[spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

The full root-package run on a Redis Software Flex fixture for #850 (`REDIS_URI`
set to a `go/flex-setup.sh` database) found three test-side problems that are
present on `main`. Its [validation](../flex-read-shortcuts-828-831/validation.md#full-root-package-on-flex)
lists each with the same cause on the trees before and after its fix, and its
[plan](../flex-read-shortcuts-828-831/plan.md#follow-ups) lists them as
follow-ups:

- `go/flex-setup.sh` installs the fixture's certificate only for the proxy. The
  management API keeps Software's own self-signed certificate (valid for
  `cluster.local`, not `localhost`). When `REDIS_SOFTWARE_API` points at the
  fixture, the ACL tests that create users through the API fail TLS
  verification: 16 failures in each #850 run.
- `TestSQLAlterType` expects index attributes without the Flex TAG key mirrors
  (#677), so it fails in Flex mode.
- `TestSQLRekeyKilled/committed` gives its child 45 s to reach its native crash
  boundary. On the #850 Flex fixtures (m7i.4xlarge) the child needed
  35.5–44.8 s with either tree, and it failed twice.

## Desired outcome

- A `flex-setup.sh` fixture's management API is trusted with the fixture's CA,
  as a `software-setup.sh` fixture's is, and setup proves it before continuing.
- `TestSQLAlterType` checks the exact index attributes in both modes.
- `TestSQLRekeyKilled` doesn't fail a slow but live Flex child, while a child
  that never reaches its boundary still fails before the package timeout.
- The three tests and the ACL tests pass on a Flex fixture with
  `REDIS_SOFTWARE_API` set, and still pass on RAM Software with verified 4x QPF.

## Exclusions

- No driver behavior changes.
- `flex-test.env` keeps exporting only `REDIS_FLEX_URI` and `SSL_CERT_FILE`.
  Exporting `REDIS_SOFTWARE_API` there would redirect the ACL harness when both
  env files are sourced for a RAM `REDIS_URI`.
- The other #850 Flex failures (the Search disk budget window after large drops,
  `TestSQLTagLongValues`, `TestSQLWideHashFetchBothAPIs`) are server behaviors
  tracked separately.
- No timing or performance claims.
