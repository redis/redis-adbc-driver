# Retry macOS validation evidence uploads

Date: 2026-12-18. Baseline: `6deb1f07`.

The [December 18 nightly](https://github.com/redis/redis-adbc-driver/actions/runs/50269752530/job/155048787497) passed the macOS native validation steps, then failed creating the evidence artifact with `ENOTFOUND`. This skipped macOS packaging and the downstream wheel-client checks.

Give a transient artifact-service failure one retry within the macOS job. See the [specification](spec.md) and [verification plan](plan.md).
