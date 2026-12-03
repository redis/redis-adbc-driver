# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex_unmanaged.go`: `flexMembershipField`,
  `unmanagedMembershipSchema`, `unmanagedMembershipAttr`.
- `go/unmanaged_ingest_source.go`, `go/unmanaged_replace.go`: build and check
  the index through them; the replacement preflight allows the Flex
  membership attribute.
- `go/flex_unmanaged_membership_test.go`: unit test of both shapes.
- `go/unmanaged_replace_integration_test.go`: the index assertion is
  mode-aware, and a second replacement runs over the index the first built.
- `docs/unmanaged-tables.md`, `docs/unmanaged-arrow-replace.md`,
  `docs/redis-flex.md`.

## Order

1. On the Flex test database, check which membership index definitions Search
   on Flex accepts and that each keeps every row a member.
2. Change the index definition and checks; run #784's 15 tests on Flex.
3. Extend the replacement test; check that it fails without the preflight
   change.
4. Unit-only pass, static checks, the unmanaged Arrow tests on RAM, and the
   full Go suite on Flex.
