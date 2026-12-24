# Specification

2026-12-24. [Intent](intent.md) · [Plan and verification](plan.md)

- SQL parsing shares a budget of 256 active recursive grammar levels across
  expression descent, subqueries, CTEs, parenthesized joins and their lookahead,
  and grouping sets. Exceeding the budget returns invalid argument with
  SQLSTATE `54001`. Sequential list items release the budget as they return.
- A statement accepts parameter positions 1 through 65,535. Apply the same
  ceiling to numbered and anonymous placeholders and verify it again before
  allocating parameter metadata. Exceeding it returns invalid argument with
  SQLSTATE `54000`.
- Apply these limits before execution. Arrow ingestion and Substrait keep
  their existing input rules.
