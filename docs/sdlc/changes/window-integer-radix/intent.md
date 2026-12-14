# Intent

Large unsorted analytic windows currently compare evaluated SQL values
throughout the sort. Use radix sorting when the key has the same signed
integer representation as its SQL order. Preserve peers and input-order
ties. Use native integer partition IDs to avoid encoding and hashing a
string for each row with one integer partition key. Running MIN and MAX
can retain only the current extremum when the frame never drops rows.

Requested Dec 12, 2026. Driver baseline `3ee7a1eb`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)
