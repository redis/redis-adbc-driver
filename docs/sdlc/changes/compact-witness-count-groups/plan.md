# Verification plan

- Check separately typed NULL, empty and zero group components, signed
  extrema, split group counts, and malformed reply bounds.
- Run the same independently calculated SQL in both modes on Redis Software
  with verified active 4× QPF. Check grouped rows, represented rows and the
  pages used by the exact witness command.
- Compare full-fetch Q21 on dedicated EC2 with the gate off and on. Record
  validated output, compact groups, allocation samples and query latency.

[Intent](intent.md) · [Specification](spec.md)
