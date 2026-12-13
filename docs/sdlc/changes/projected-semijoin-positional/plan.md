# Verification plan

1. Compare positional and map decoders with a signed bitmap, an absent
   key, an outer NULL, and an unresolved sibling probe.
2. Check a multi-page signed integer anti-join and compare exact SQL
   results, bitmap bytes and page counts with the reuse gate on and off.
3. Measure canonical TPC-H Q22 and a repeated gate control on a dedicated
   EC2 instance with Redis Software and active 4× QPF. Verify independent
   result validation and record positional pages alongside latency.

[Intent](intent.md) · [Specification](spec.md)
