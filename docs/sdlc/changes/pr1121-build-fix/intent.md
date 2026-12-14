# Intent

Date: 2026-12-14. Status: implemented, pending CI. Requestor: repository user
asking to fix [PR #1121](https://github.com/redis/redis-adbc-driver/pull/1121).
Source: `cb51496d1713d6bd59fb7fb111e408c78221ae9c`.

The stacked native grouped Decimal Top-K code calls an undefined comparator,
preventing the driver build and test discovery. Restore compilation while
preserving exact ordering for both Decimal128 and promoted integer sums.
Pipeline behavior and historical benchmark results are outside this fix.

See [specification](spec.md) and [plan and evidence](plan.md).
