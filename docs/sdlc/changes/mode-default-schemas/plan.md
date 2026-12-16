# Mode default schemas: plan and evidence

Date: 2026-12-16. Source: `9ca274e3`. Status: implemented and validated locally.
See [intent](intent.md) and [spec](spec.md).

1. Add non-live schema constants, visibility and implicit-default resolution.
2. Select the unmanaged adoption destination without mutating caller options.
3. Cover defaults, deferred options and explicit overrides; update current docs.
4. Run unit checks and attempt a dedicated verified Software fixture.

Validation:

- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  passed; integration tests skipped without endpoints.
- Dedicated Redis Software 8.8.0 fixture created through `make -C go redis-up`;
  setup verified active 4x QPF, six Search workers and effective routing settings.
- Focused Software tests passed without skips: database defaults, deferred
  options, live SQL/Arrow, managed inspection/copy/adoption, unmanaged adoption,
  unqualified queries, search-path reset, and live schema lifecycle suites.
- `git diff --check` passed. Self-review covered mode precedence, explicit
  overrides, caller-map isolation, legacy schema visibility and ownership.
  No benchmark claims or storage-format changes. No issue or PR created.

Existing named live schemas using either newly reserved name remain eligible
for lookup, so the new defaults do not change their ownership. New live schemas
cannot claim the built-in managed/unmanaged namespaces. Human review is pending.

