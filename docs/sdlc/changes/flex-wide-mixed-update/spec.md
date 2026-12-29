# Live mixed-update contract

- Retain the existing Redis Function path when it succeeds. The bounded
  fallback is eligible only after a native argument-admission refusal for
  that function and a row packet within the existing 64 MiB ceiling.
- Copy the watched source to an expiring, private scratch HASH in its Redis
  slot. Apply both changes there and publish with one server-side RENAME
  and expiration restoration. Large field values stay outside Lua.
- Preserve application key and untouched fields, including their field
  expirations. Preserve the original key expiration in absolute milliseconds.
  A failed scratch operation or a WATCH conflict leaves the source unchanged.
  An uncertain reply is never replayed.
- Preserve source HSET and HDEL permission checks. The fallback additionally
  needs PEXPIRETIME, PERSIST and RENAME. Fixture schemas declared live must
  exercise the live path and remove their private test rows on cleanup.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
