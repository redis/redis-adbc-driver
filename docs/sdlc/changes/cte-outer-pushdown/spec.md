# Spec

2026-11-29; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

`ctePushdowns` now admits FROM lists whose join items are inner, comma, cross or LEFT joins. It still returns nothing for RIGHT or FULL joins, LATERAL, NATURAL, USING, parenthesized groups, table functions and column aliases, as before.

## Which item a conjunct reads

A WHERE conjunct reads one FROM item when one of these holds:
- **Qualified columns:** all its columns share one qualifier (`soleQualifier`), as before.
- **Unqualified columns:** this is new, and applies only in a FROM list with a LEFT JOIN whose every item is a WITH query of the statement with known output names (`cteOutputNames`: its column list, or each select item's alias or column name, with no star or unnamed expression). All the conjunct's columns are unqualified, and each is an output of exactly one FROM item, the same one for every column.

Without a LEFT JOIN, an unqualified conjunct still reads no item. So a single reference to a WITH query over a `UNION ALL` stays a deferred view, as before.

## What is pushed

- **Preserved items:** a conjunct that reads a preserved item (the first, or an inner join's) is pushed into it, as before. WHERE drops the joined rows of the item's rows it fails, whatever the outer joins add.
- **NULL-supplying items:** a LEFT JOIN's NULL-supplying item takes no WHERE conjunct, because WHERE filters its NULL-extended rows.
- **Implied equalities:** for each top-level ON equality `n.a = p.b` between a NULL-supplying item n and a preserved item p, with `p.b = c` among the conjuncts pushed into p and c constant, n takes `n.a = c`. Every row that WHERE keeps has p.b = c, so an n row without n.a = c joins none of them, and dropping it changes no result row.
- **Sharing,** as before: a WITH query is pushed only when every reference to it in the FROM list takes a conjunct. Its references share one evaluation with the OR of theirs.

`pushIntoSelect` then pushes them below a GROUP BY when they read its plain grouping columns. Q78's years are `d_year`, which reaches each query's `date_dim`.

## Not covered

- **Implied conjuncts** other than equalities to constants, such as ranges.
- **ON conjuncts on the NULL-supplying item alone.**
