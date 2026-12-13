# Verification plan

- Verify signed and date comparison binding for the existing V5 plan contract.
- Compare gate-off and gate-on SQL rows to an independent count using
  duplicate suppliers and orders, NULL group and witness keys, and a
  filtered anti-witness.
- Verify fewer decoded rows with active Redis Software 4× QPF.
- Compare canonical TPC-H Q21 in the matched dedicated Arm64 workload,
  recording grouped witness and decoded row counters.

[Intent](intent.md) · [Specification](spec.md)
