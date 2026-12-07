# Plan

Date: 2026-12-07. Base: `4a641e2f`. Status: implemented and measured; maintainer review pending.

1. Verify current company provisioning policy and apply creation-time tags.
2. Extend the existing isolated harness with explicit PostgreSQL ADBC and
   ClickHouse Arrow adapters, source loading and exported dialect SQL.
3. Run existing harness checks and focused adapter checks.
4. Provision three identical hosts; verify resource allocation, server versions,
   Redis distribution and effective QPF. Generate each suite only at SF 0.1.
5. Run all queries, validate every result and investigate failures without
   hiding or weakening validation. Retain raw attempts when rerunning.
6. Review sanitized evidence, publish results and harness in a GitHub PR,
   and terminate temporary resources.

See [intent](intent.md) and [spec](spec.md).

Evidence: [validation](validation.md), [PR #869](https://github.com/redis/redis-adbc-driver/pull/869).

Completed: all three SF 0.1 suites, all four engines, all 2,144 outputs validated;
public EC2 rerun/bootstrap/collector scripts saved and exercised; main README
performance section updated; owned EC2 resources cleaned up. Earlier attempts
are retained separately and operational material remains private.
