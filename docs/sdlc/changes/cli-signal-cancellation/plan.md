# Implementation and evidence

See [intent](intent.md) and [spec](spec.md).

1. Added a signal-aware runner with a cancel-cause context, buffered completion and signal channels, a 30-second grace deadline, and second-signal termination.
2. Connected the CLI entry point and documented the shutdown/exit-status contract in the driver reference.
3. Added real-signal subprocess tests and isolated normal-result/deadline tests. Full CLI package tests pass on macOS arm64 with REDIS_URI unset. Integration cases skip; no live Redis cancellation/cleanup guarantee is asserted.

Review: inspected signal subscription lifetime, single invocation, context cancellation, original-error preservation and bounded wait. No storage, source ownership, ACL policy, replay, or recovery protocol changes. Human review pending.

Validation commands (all passed):

- `env -u REDIS_URI go test -count=1 -p 1 ./cmd/redis-adbc`
- `env -u REDIS_URI go test -race -count=1 -p 1 ./cmd/redis-adbc`
- `env -u REDIS_URI go vet ./cmd/redis-adbc`
- `git diff --check`

Also merged the independent #1143 diagnostics branch into a temporary validation branch: merge was conflict-free; the full CLI race tests and go vet passed with both changes together. The validation branch was removed afterward.
