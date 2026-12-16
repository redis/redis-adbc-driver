# Mode default schemas: intent

Date: 2026-12-16. Source: `9ca274e3`. Status: implementation.
Requestor: repository user in this session.

Use `redis_live`, `redis_managed` and `redis_unmanaged` as mode defaults.
Preserve explicit overrides and existing data. No migration, storage-format or
benchmark changes. See [spec](spec.md) and [plan](plan.md).
