# Verification plan

- Compare row order and peer boundaries against comparison sorting for
  signed extremes, descending dates, NULL placement, ties and fallback.
- Compare partition IDs for mixed integer widths, NULLs, and fallback.
- Compare running prefix extrema against the frame deque.
- Run SQL checksums with each optimization enabled and disabled and verify
  their respective execution receipts.
- On a dedicated Redis Software EC2 instance, time the same candidate
  with the gate enabled and disabled. Include already-ordered input as a
  fallback control and record scope for canonical TPC-DS Q51.

[Intent](intent.md) · [Specification](spec.md)
