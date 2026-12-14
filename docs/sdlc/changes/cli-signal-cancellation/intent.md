# CLI signal cancellation

Date: 2026-12-14. Status: implemented, pending review. Requestor: repository user. Author: Codex.
Base: c775ae2fe23e781478a9341f42113560e13fc335. Issue: [#1144](https://github.com/redis/redis-adbc-driver/issues/1144).

Let CLI operators cancel long-running work through the existing operation context and allow bounded cleanup before process exit. Do not retry mutations or claim rollback of acknowledged work.

See [spec](spec.md) and [plan and evidence](plan.md).
