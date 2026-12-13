# Reduce cross-branch work in snowflake joins

For queries such as TPC-DS Q72, a filtered date dimension can narrow a second date dimension before HASH fetch. A singleton dimension lookup can also fix the week used to select rows from a high-fanout inventory bucket. Reuse the join's existing bounds, exact result checks and typed row storage.

[Specification](spec.md) · [Verification](plan.md)
