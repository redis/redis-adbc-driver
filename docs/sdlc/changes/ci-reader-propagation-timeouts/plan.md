# Plan and evidence

Date: 2026-12-14. Source: `0aa53d534c`. Author: Codex. Status: locally validated; GitHub checks pending.
See [intent](intent.md) and [spec](spec.md).

1. Inspect current failures and preserve their run links in the intent.
2. Share a bounded SELECT propagation helper and apply it independently to
   both shared-role readers. Preserve complete result and denial checks.
3. Resolve inspection socket timeouts with the existing driver policy before
   standalone/Cluster API construction. Retain explicit URI overrides.
4. Run focused Software tests after fixture API/QPF verification, unit-only
   tests, formatting and vet. Record actual outcomes below.
5. Review lifecycle, ownership and security against REVIEW.md; submit a draft PR.

## Failure evidence

The PR's shared-role reader failed FT.INFO with NOPERM immediately after a
successful query by the other reader. The nightly wide aggregate's projected
AVG(c2) and COUNT(DISTINCT c2) timed out after about five seconds, while its
successful complete-image queries took 12 seconds or more. The raw inspection
client bypassed the driver's documented five-minute socket default.

## Validation

- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  passed all packages; Redis integration tests skipped as expected.
- `go vet ./...`, `gofmt -l` on changed Go files and `git diff --check`:
  passed.
- `software-setup.sh --exec go test -count=1 -p 1 -run
  '^TestSQLRBACSelect$' -v .`: passed (25.029s), including shared-role reads,
  denied-table/control mutations, transport-failure and grant/revoke checks.
- `software-setup.sh --exec` with `SOFTWARE_OSS_CLUSTER=1`, forwarding the
  verified URI only as `REDIS_SNAPSHOT_URI`, then `go test -race -count=1
  -p 1 -timeout=15m -run '^TestUnmanagedWideFullAggregateProjection$' -v .`:
  passed (37.545s), all four query subtests. Complete fetched outputs matched
  the complete-image oracle and the public Arrow execution; worker grants
  were bounded and released.
- Draft [PR #1141](https://github.com/redis/redis-adbc-driver/pull/1141)
  carries GitHub checks; their final status remains separate from local evidence.

Both live fixtures use Redis Software 8.8 with three primary shards. The owned
setup verified active scaling factor 4, six Search workers, mnp routing and 32
connections before tests. Local client: macOS arm64, Docker published TLS port.
This is correctness validation, not benchmark evidence.

## Review

Codex reviewed correctness/lifecycle, security/ownership and intent/evidence per
REVIEW.md. The change affects test helpers only. Readers release every returned
Arrow reader and close every statement before another attempt. Retries are
bounded permission-refused SELECTs; denied writes and wrong results remain
failures. Explicit URI timeouts survive the inspection default resolution.
No required gates, known failures or production behavior changed. Human review
is pending; this review does not constitute maintainer approval.
