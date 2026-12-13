# Verification plan

- Compare exact aggregate results with the execution gate off and on, using a
  Redis Software fixture with verified active 4× QPF. Cover signed bounds, NULLs,
  duplicate keys, and the difference between text with and without a trailing
  space.
- Compare an output that reads the known literal and an output that reads an
  additional dimension field. Confirm the latter keeps the ordinary build.
- Test dedicated Arm64 EC2 canonical Q72 with the same projection profile
  in both phases. Record exact results, changed read counters and latency.

[Intent](intent.md) · [Specification](spec.md)
