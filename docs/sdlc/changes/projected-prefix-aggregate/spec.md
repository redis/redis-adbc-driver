# Prefix aggregates with an optional anti-membership bitmap

The driver admits a homogeneous list of ASCII prefix equalities and an exact
fixed-point lower bound. It reuses a pinned projection and transfers the
already validated anti-membership bitmap for eligible grouped reductions.
The module returns counts and signed coefficients. The driver keeps the SQL
average result precision and decimal sum finalization.

The comparison is strict. The driver floors thresholds to the source scale
so it preserves fractional and negative cutoffs. NULL phone or balance
values never pass. A NULL anti key survives the membership check. Plans
without the required expressions, projection, capability, and bounded bitmap
use the ordinary execution path.

[Intent](intent.md) · [Verification plan](plan.md)
