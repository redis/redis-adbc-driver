# Prove empty streamed joins from shared fact keys

Drafted on 2026-12-12 for Albert Wong from driver main at `ec4faf80`.

Several independent dimensions can join to the same fact key. Even when
each dimension has qualifying rows, the join has no result if no key occurs
in both. Preparing these dimensions first can avoid scanning a large fact
and unrelated dimensions. TPC-DS Q64 connects its filtered item input and
catalog-sales CTE through a shared sales item key. This path also applies
when the individual inputs have qualifying rows.

See the [specification](spec.md) and [verification plan](plan.md).
