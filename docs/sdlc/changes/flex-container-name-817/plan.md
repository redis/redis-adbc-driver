# Plan

Date: 2026-12-04. Source base: `17573a06`. Author: Claude. See [intent](intent.md),
[spec](spec.md) and [validation](validation.md).

1. Reproduce the conflict with `main` on a dedicated host: checkout A starts and
   stops the default Flex fixture; checkout B, with its own project and ports,
   runs `flex-setup.sh`.
2. Make the name configurable in `go/compose.yaml` and add the ownership check
   to `go/flex-setup.sh`, modeled on `go/software-setup.sh`.
3. Document the second-checkout variables in `docs/driver-reference.md`.
4. Verify the refusals, two concurrent fixtures, reuse, each fixture's network
   namespace route, and the Flex test subset against both fixtures at once.
