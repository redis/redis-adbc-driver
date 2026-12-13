# Verification plan

- Compare both settings against independently calculated SQL on Redis
  Software with verified active 4× QPF.
- Verify fewer request waves with unchanged page counts, exact groups and
  unreachable-scalar behavior.
- Use the gate in a dedicated, matched Q22 control if a subsequent parity
  check identifies the query as a remaining gap.

[Intent](intent.md) · [Specification](spec.md)
