# Verification plan

- Check signed threshold conversion and partial-reply validation.
- Compare both gates on Redis Software with verified 4× QPF and independent
  group results including a NULL anti key.
- Use canonical TPC-H Q22 and the existing projection on dedicated Arm64 EC2.
  Record exact results, scalar and grouped page counters, decoded rows,
  IPC transfer, and end-to-end medians.

[Intent](intent.md) · [Specification](spec.md)
