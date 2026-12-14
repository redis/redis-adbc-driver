# Implementation and verification

- Compare both execution paths on a Q7 fixture with two aliases of the same nation table, reversed country pairs, duplicate facts, NULL measures and dates outside the selected interval.
- Verify that distinct group keys activate two projected joins and that overlapping alternatives use the original execution.
- Re-run the existing projected derived-profit regression.
- Measure the original and candidate full-fetch latency and query validation on dedicated Arm64 EC2.

The Q7-shaped exact SQL regression and the existing projected profit regressions passed on Redis Software 8.8 with active verified 4× QPF.

[Intent](intent.md) · [Specification](spec.md)
