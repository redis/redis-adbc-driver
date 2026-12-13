# Implementation and verification

- Use a Redis Software fixture with active verified 4× QPF and Arrow module compute.
- Compare both paths on the projected Q8 shape and verify numerator and denominator when amounts or labels are NULL, when multiple labels contribute, and when a missing join key would otherwise contribute.
- Prove that discontinuous label keys leave the prior executor in charge.
- Run canonical Q8 on dedicated Arm64 EC2 with the full benchmark projections. Verify every full result before comparing medians.

[Intent](intent.md) · [Specification](spec.md)
