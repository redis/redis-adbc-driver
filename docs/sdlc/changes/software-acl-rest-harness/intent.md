# Intent

2026-12-04; base: `main` (`83405912`). Requested in a Claude Code session,
after the [driver-house-cleaning](../driver-house-cleaning/validation.md)
integration run: "for the acl setuser, we shouldn't have skipped it and just
make the calls to the rest API if needed", and the Flex and Cluster API tests
should run on provisioned fixtures rather than skip. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

On Redis Software, the default development and test environment, the 20 ACL
integration tests skipped. The harness created users with `ACL SETUSER`, which
the Software proxy refuses, and read denials with `ACL LOG`, which it also
refuses. `TestSQLRBACSelect` skipped unless a separate variable named the
management API. Software manages users through that API, and the fixture
setup already owns it, so the skips hid coverage that the fixture can provide.

The same run skipped every test gated on a fixture CI doesn't provision: Flex,
the Cluster API, Software principals, CONFIG-controlled OSS policy, and server
pause.

## Desired outcome

- The ACL tests run unchanged on Software. They create the same users, with
  the same rules, through the management API, and read denials from each
  primary shard's ACL LOG.
- `make redis-up` provides what that needs, so CI's Software shards run them.
- Each opt-in correctness gate runs once on a fixture that meets its
  documented conditions, and any test that fails there is fixed.

## Exclusions

- Opt-in performance profiles and diagnostics (the requester chose
  correctness only).
- No driver behavior changes.
- No new CI jobs for the opt-in fixtures. They still run by hand.
