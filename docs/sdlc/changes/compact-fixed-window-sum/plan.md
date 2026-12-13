# Verification plan

- Check signed widening, exact preservation of already emitted prefixes,
  stable group output, NULL group keys, and NULL sums.
- Compare independent outputs and selection counters with the gate on and off
  against Redis Software with verified active 4× QPF.
- Compare canonical Q51 at the same input and revision pair on dedicated Arm64.
  Record group counts, warm allocations, and full-fetch latency.

[Intent](intent.md) · [Specification](spec.md)
