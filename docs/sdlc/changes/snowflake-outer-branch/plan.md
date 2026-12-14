# Plan

2026-11-30 (base main `d9d9df0f`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read how `planSnowflakeShape` classifies outer items' ON conjuncts, builds the spanning tree and branch plans, and where Q72 is refused: the outer edges that do not touch the fact, and the date arithmetic residual.
2. Admit an outer leaf under one inner partner. Keep it a LEFT JOIN at the end of `snowflakeBranchPlan`'s join, and keep conditions on it out of the branch.
3. Add `TestSnowflakeOuterBranchLeafMatchesEagerJoin`. It compares the streamed join with the eager join, with the branch both streamed and eager, for:
   - a leaf;
   - a Q72 shape (two outer leaves, one deeper, with residuals);
   - an anti-join;
   - a cross-branch residual on the outer member;
   - a later inner join's ON on it;
   - a composite ON.

   Add `TestSnowflakeOuterBranchLeafRejectsUnsafeShapes`. Run them on main's planner, and with the outer members' joins or their conditions mutated, and record the failures.
4. Add guarded date arithmetic: the operand guards, the refusal for the fact, and the check before preparation, with the eager fallback.
5. Add tests over a date relation with one date32 date beyond PostgreSQL's range:
   - `TestSnowflakeDateArithmeticResidual`: in branch, `-` and literal-first forms, Q72 whole, across branches;
   - `TestSnowflakeDateGuardFallsBack`: the eager outcome, an error or rows, and a pushed filter that excludes the date;
   - `TestSnowflakeDateGuardRefusesFactOperand`.

   Mutate the arithmetic admission, the check and the fact refusal, and record the failures.
6. Run all 99 TPC-DS queries at SF 0.1. Q72 read 7× the eager join's rows, 20–35% slower in a same-fixture A/B.
   - Add `reduceSnowflakeCrossKeys`. Recorded stages showed that at SF 0.1 it drops `inventory` branch rows only after reading them all.
   - So also add sideways reads.

   Tests:
   - `TestSnowflakeCrossKeysReduceDimensions`: Q72's weeks with NULLs, TPC-H Q5, a reduced LEFT JOIN, and a branch read sideways;
   - `TestSnowflakeCrossKeysOnlyBetweenInnerBranches`.

   Mutate both, and record the failures.
7. Run the unit-only suite, and the join, outer join, aggregate and Flex integration tests on a Software RAM fixture with verified 4x QPF. Update `TestSQLSnowflakeJoinsManaged`'s Q5 plan expectation to the reduced, streamed plan.
8. Run Q72 at SF1 on Software Flex with client memory sampled and a heap-profiling build, and all 99 TPC-DS queries at SF 0.1.
