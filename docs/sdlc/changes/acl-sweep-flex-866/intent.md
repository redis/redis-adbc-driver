# Intent

2026-12-05. Requested by the repository owner as GitHub issue #866, on `main` `79835641`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

`TestACLSweep` fails intermittently in the Flex `REDIS_URI` suite, at its last forbidden-row count:

```
sweep_integration_test.go:193: direct permission probe changed forbidden rows
```

It failed in the suite's first GitHub Actions run (#863's pull request) and in one earlier full Flex run on EC2 (see [#841's record](../flex-uri-suite-ci/validation.md)). It passed in other full Flex runs and passes in default mode on RAM, so it isn't on the known-failures list.

The test drops two pinned tables, releases the pin, and sweeps as a user who may delete `public` rows but not `it_sw_acls` rows. Up to the failing line it had confirmed that the forbidden row existed and that a direct `DEL` of it was refused. The failing count is `KEYS <prefix>*` on each primary, and its message gives neither the count nor the keys. Whether the row disappeared, another key appeared, or `KEYS` miscounted isn't known, and neither is which actor, if any, changed the keyspace.

Release binaries waits for this suite (#863), so a recurrence at a release tag withholds that release's assets and its PyPI publication.

## Desired outcome

- A failure of any of the test's count checks reports the count, the keys that `KEYS` and `SCAN` found, whether the forbidden row exists, the dropped generation's reclamation records, and any snapshot collector running in the test process.
- The cause is found where it can be established, and the test or the driver is fixed accordingly.
- The test is neither skipped nor added to the known-failures list while the cause is unknown.

## Exclusions

- No assertion is weakened.
- No timing claims.
