# Specification

Date: 2026-12-07. Base: `4a641e2f`. Status: implemented and measured; maintainer review pending.

Use three identical dedicated EC2 hosts, one suite per host. Run engines in
sequential isolated child processes. Use identical generated SF 0.1 data and
normalized schemas; export upstream SQL and explicit dialect translations.
Verify Redis Software through its management API, including active 4x QPF,
six Search workers, mnp routing and 32 connections, before timing. Use RESP3,
authentication and verified TLS for Redis. Do not change driver behavior.

One warm-up and three timed complete fetches per query; connection setup,
loading, SQL transpilation, export and validation are outside query timing.
Validate warm-up and every timed result through the existing digest-verified,
disk-backed multiset comparison, preserving duplicates, NULLs and tolerance
(relative 1e-7, absolute 1e-6). Ordering and exact Arrow type identity are not
validated. Preserve failures and mismatches; report ratios only for validated
pairs. PostgreSQL NUMERIC text is decoded using Arrow field type metadata.
The existing narrow Q78 reference correction applies to PostgreSQL numeric
semantics as well as Redis, and must be recorded when used.

Publish versions, source revision/hashes, resource profile, route, query SQL,
all timings and validation statuses. Retain operational evidence privately.
Terminate owned EC2 instances and remove owned temporary security resources.

See [intent](intent.md) and [plan](plan.md).

Evidence: [validation](validation.md), [PR #869](https://github.com/redis/redis-adbc-driver/pull/869).
