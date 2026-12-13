# Reduce projected customer prefixes in the Arrow module

TPC-H Q22 materializes customers for a scalar average and again for
a grouped sum after an exact anti-membership check. The required text,
decimal, and integer fields are already in the immutable Arrow projection.
Reduce those rows alongside their projection and return exact partials.

[Specification](spec.md) · [Verification plan](plan.md)
