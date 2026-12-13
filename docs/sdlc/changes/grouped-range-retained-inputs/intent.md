# Group retained inputs before range counting

2026-12-13. Follow-up to the projected inventory range counts and the separate LEFT pair count.

TPC-DS Q72 can count inventory matches in the module, but it still constructs retained sales and dimension rows in the driver. Group the eligible part of that join in TABLEJOIN V4 and pass its exact multiplicities into the existing range reducer.

[Specification](spec.md) · [Verification plan](plan.md)
