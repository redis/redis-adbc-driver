# Spec

2026-12-04. See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Flex fixture certificate

After the cluster bootstraps, `flex-setup.sh` does what `software-setup.sh`
does:

- It reads `GET /v1/cluster/certificates` and compares `proxy_cert` and
  `api_cert` with `build/flex-test-tls/ca.pem`, ignoring whitespace. It never
  prints the reply, which contains private key material.
- If either differs, it sends one `PUT /v1/cluster/certificates` with both the
  `proxy` and the `api` certificate and key. Only this idempotent PUT is
  retried (`--retry 5 --retry-all-errors`, 10 s per attempt), because the API
  reloads its certificate and a reply can be cut off.
- In every run, reused fixture included, it then waits (up to 120 tries, 2 s
  apart) until `GET /v1/cluster` succeeds with `--cacert` and hostname
  verification, and fails setup otherwise.

## TestSQLAlterType

`attrTypes` lists an attribute as `field AS attribute TYPE` when FT.INFO's
attribute name differs from its identifier, and as `field TYPE` otherwise. In
default mode no `it_at` attribute has an alias, so its four expectations are
unchanged. In Flex mode the first expectation, before Flex mode's asserted
ALTER TABLE refusal, is the whole list with both mirrors:

```text
__rowid NUMERIC, __adbc_snapshot_deleted NUMERIC, id NUMERIC, id AS __adbc_ktag_id TAG, c TAG, n NUMERIC, n AS __adbc_ktag_n TAG, v TAG
```

The comparison stays an exact string match in both modes.

## TestSQLRekeyKilled

The parent's wait for the child's boundary record is a liveness bound: 45 s in
default mode, 3 minutes in Flex mode (four times the longest #850 measurement,
44.8 s). The test logs how long the child took. A timeout names the bound.

Nothing after the boundary depends on how long the child took to reach it:

- the parent's pinned `inspectionSnapshot`, and the child's pin and workspace
  while it stages, renew every `snapshotLease`/4 (30 s of a 2-minute lease;
  `snapshotPin.heartbeat`). A committed workspace no longer renews, but the
  child reaches its committed boundary right after publication, and the time
  before that doesn't change the window from the boundary to the kill;
- the child's statement keeps the 15-minute default `statement_timeout`;
- control expiry is advanced explicitly (`expireRekeyControl`) only after
  `Wait` confirms the child's death.

The validation confirms this on Flex with an uncommitted experiment build whose
child holds its boundary report for 150 s, longer than the lease.
