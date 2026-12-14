# Implementation and evidence

See [intent](intent.md) and [spec](spec.md).

1. Added subprocess tests that invoke the real main function through the test executable. Before the fix, five cases failed on missing diagnostics.
2. Added the printed marker to usageError and centralized positional-argument classification through parseFlags.
3. Verified the full CLI package with REDIS_URI unset: `env -u REDIS_URI go test -count=1 -p 1 ./cmd/redis-adbc` passed on macOS arm64. Integration cases skip without an endpoint; this is not Redis compatibility evidence.

Review: inspected correctness/exit status, diagnostic duplication, help and credential-free test inputs. No SQL, storage, ACL policy, ownership or server protocol changes. Human review pending. No server tests required for this argument-handling change.
