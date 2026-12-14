# Plan and evidence

1. Merge main and retain both native capture branches.
2. Run the unit-only package suite, formatting and vet checks.
3. Establish a dedicated Redis Software fixture with verified active 4x QPF;
   run focused DISTINCT and HAVING tests, reporting native-module skips.
4. Push the merge repair to the existing PR branch.

The conflict was reproduced by merging `7714c197` into `c78205fa`.
Validation results are recorded below after execution. No benchmark rerun or
performance claim is part of this repair.

[Intent](intent.md) · [Specification](spec.md)
