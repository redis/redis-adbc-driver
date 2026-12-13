# Reduce strict range joins at their Arrow projection

Canonical Q72 reads and joins a large projected inventory input. For an
order-independent exact aggregate, each fact-side key and threshold needs
the matching group multiplicity. Compute that count on the pinned Arrow
pages and avoid reconstructing individual matching rows.

[Specification](spec.md) · [Verification plan](plan.md)
