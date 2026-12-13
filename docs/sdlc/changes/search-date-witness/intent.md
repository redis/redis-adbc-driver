# Reduce grouped EXISTS with an indexed candidate set

TPC-H Q4 currently scans the full projected lineitem generation to prove a match for each of 5,552 order keys. The published index already supports an exact union on the inner order key. Measuring that access path separately shows whether limiting the date comparison to its candidates is faster than the projected witness.
