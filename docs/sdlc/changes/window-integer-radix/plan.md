# Verification plan

- Compare row order and peer boundaries against comparison sorting for
  signed extremes, descending dates, NULL placement, ties and fallback.
- Run a SQL checksum with radix sorting enabled and disabled and verify
  the execution receipt in each mode.
- On a dedicated Redis Software EC2 instance, time the same candidate
  with the gate enabled and disabled. Include already-ordered input as a
  fallback control and record scope for canonical TPC-DS Q51.

[Intent](intent.md) · [Specification](spec.md)
