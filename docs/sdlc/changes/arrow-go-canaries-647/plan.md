# Plan

2026-12-07; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Confirm upstream state: no arrow-go release after v18.9.0, and #1550, #1570, #1600 and #1641 present on main but in no tag.
2. Add `TestArrowGoWorkaroundCanaries` and the two outcome tests. Run them on v18.9.0.
3. Show the outcome tests are sensitive: with an `-overlay` that removes the NULL workarounds, on v18.9.0, they must fail with Arrow's NULL buffer error.
4. On a Linux EC2 host, pre-qualify against Arrow Go main in a scratch tree:
   - canaries with the workarounds still in place;
   - the unit pass with and without the removal patch;
   - the `driverlib` race/`checkptr` gate and a shared library build;
   - the C-boundary Python tests with that library, on a verified 4x QPF Software fixture;
   - a status/SQLSTATE probe for NULL Map keys through `Bind` and `BindStream`;
   - the ASAN/UBSAN ownership probes, including sliced STRUCT (#460).
5. Run the branch's unit pass, full Software suite and ADBC validation.
6. Leave #647 open. At the release:
   - bump, delete the canaries that fail, and apply the removal;
   - keep the Map status contract;
   - decide whether Go callers' zero-buffer NULL arrays stay accepted (`TestCImportedNullValidation`);
   - re-qualify #460.

No merge, release or human review approval is inferred.
