# Verification plan

- Compare sort order and peer boundaries with the generic path for signed
  integer extremes, dates, ties, NULLs and mixed domains.
- Verify that peer-sensitive frames or ranking calls prevent elision.
- Compare independently computed checksums and selection counters with each
  gate off and on against Redis Software with verified active 4× QPF.
- Measure the same controls and canonical Q51 on dedicated Arm64 EC2.

[Intent](intent.md) · [Specification](spec.md)
