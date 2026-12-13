# Verification plan

- Check canonical varints, fragmented replies, invalid ordinals and members,
  NULL behavior and the extremes of the signed range.
- Compare older and compact commands on Redis Software with verified active
  4× QPF. Fetch complete independent SQL results and compare wire bytes.
- Measure the compact option on canonical Q21 on dedicated Arm64 EC2. Keep
  the same sources, data, SQL, and PostgreSQL reference for the paired control.

[Intent](intent.md) · [Specification](spec.md)
