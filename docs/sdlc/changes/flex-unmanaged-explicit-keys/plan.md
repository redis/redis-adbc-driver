# Implementation and checks

1. Reproduce the finite-key SELECT and CHAR equality on RAM and Flex.
2. Reuse bounded unmanaged membership proofs for explicit key sets and
   retain scan semantics for non-byte-exact equality.
3. Exercise duplicate and NULL arms, multiple prefixes, application index
   filtering, non-key residuals, UPDATE, and both padded key variants.
4. Rerun focused Go and full native ADBC validation on both backends.

See the [intent](intent.md) and [specification](spec.md).
