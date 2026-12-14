# Intent

Date: 2026-12-13. Status: implemented and locally validated.
Source: PR head `09e64af3164e7ffac6d0e65f38fc4808a9fbae57` and main
`e2c5447bc51a8b1cdb68428ed4acdd79bf45756d`, followed by main `e09a419a` and `9b2f434a`.
Requestor: alberttwong, asking to fix [PR #1069](https://github.com/redis/redis-adbc-driver/pull/1069).

Resolve conflicts with main while retaining native integer-range aggregation
and main's positive-join capabilities. Acceptance requires independent capability
recognition and safe behavior on truncated COMMAND INFO replies. No benchmark
rerun or native protocol change is in scope.

See [spec](spec.md) and [plan](plan.md). No maintainer approval is inferred.
