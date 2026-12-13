# Implementation and verification plan

1. Add a capability-tail entry independent of V6/ANTI, preserving truncated older module replies.
2. Bind bounded OR groups only after legacy single-column membership binding, pass exact field identities, and select V7 only when groups exist.
3. Add optional V7 plan metrics and diagnostics; extend the benchmark collector after timing, leaving query timer/validator unchanged.
4. Correct explicit Q7/Q96 projections; independently retain original-profile baseline, corrected-profile baseline and candidate comparisons.
5. Run unit boundaries and capability regressions, full sequential unit suite and vet, profile harness checks, and a verified Redis Software 4x QPF live NULL/duplicate integration.
6. Use dedicated EC2 same-fixture flag controls with full fetch and four-engine validation. Preserve failed attempts/slowdowns, exact source/binary/profile identities and cleanup receipts.

Status: full sequential unit suite and vet pass; all eight EC2 profile/harness tests pass. Focused capability/binder cases include original Q7 SQL, missing required input, combined leaf limits and older capability tails. Dedicated EC2 original Q7 ABBA control validates 100-row results across all four engines and shows 3.780809× lower latency. Live `a1cb3f90` edge integration passes both one-OR and two-AND/OR groups with exact NULL/duplicate/negative-value results; complete-source audit and verified cleanup pass, with immutable evidence linked in the verification record. See [verification](validation.md).

[Intent](intent.md) · [Specification](spec.md).
