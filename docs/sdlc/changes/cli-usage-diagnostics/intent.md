# CLI validation diagnostics

Date: 2026-12-14. Status: implemented, pending review. Requestor: repository user. Author: Codex.
Base: c775ae2fe23e781478a9341f42113560e13fc335. Issue: [#1143](https://github.com/redis/redis-adbc-driver/issues/1143).

Invalid reader-acl invocations must explain the failure on stderr rather than silently exit 2. Unknown and missing commands must also print their specific reason. Preserve successful help and avoid duplicate flag-parser errors.

See [spec](spec.md) and [plan and evidence](plan.md). No Redis behavior changes.
