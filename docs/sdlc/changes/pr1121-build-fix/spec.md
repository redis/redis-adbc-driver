# Specification

Date: 2026-12-14. Status: implemented, pending CI. Requestor and source are in
[intent](intent.md); validation is in the [plan](plan.md).

Implement `compareNativeSumCoefficients` for the existing Top-K ordering path.
All groups have the same scale, so compare exact integer coefficients. Compare
two compact sums directly as Decimal128; compare promoted sums using `big.Int`,
converting compact operands only when necessary. Never mutate either input.
NULL placement, stable ties and heap admission remain with their existing code.

Acceptance: compilation succeeds; negative, zero, positive, equal and promoted
coefficients compare correctly in both operand orders; existing Top-K and wide
pipeline tests pass. No server protocol or storage change is required.
