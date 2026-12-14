# Intent

2026-12-08. Requested in a Claude Code session: "work on follow ups", after
[#905](https://github.com/redis/redis-adbc-driver/pull/905)
([fact-first read](../fact-first-key-demand/intent.md)) listed three
follow-ups. This record covers two of them, on `main` `e2080bcf` (#905 and
[#906](https://github.com/redis/redis-adbc-driver/pull/906) merged). See
[spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

#905 reads a streamed join's fact first when its filters hold a key set of at
most 1,000 values with at most 4,096 index candidates. It then filters each
dimension by at most 1,000 distinct fact keys. #906 then let a literal `IN`
list on a TAG key mirror hold up to 16,384 keys on RAM. A 2,000-key
`o.id IN` join therefore read its fact by one mirror union, but still read all
250,000 customers. A fact of more than 4,096 candidates, such as 2,000
customers' 8,000 orders, kept the streamed plan, and so did a key demand of
more than 1,000 keys.

## Desired outcome

On RAM, a keyed fact whose key set is as long as a literal mirror union may
be is read first. Its dimensions are filtered by as many distinct keys as
such a union on their join column may hold. The fact-row limit grows with
those keys. Results, NULLs, join types and cancellation stay as in #905. Over
the limits, the plan stays the same.

## Exclusions

- Flex, the third follow-up, keeps its plans. These joins are transactional
  point joins, measured on RAM, and Flex runs the analytical workloads. Its
  shapes keep the plans they were measured with.
- No new limit constants: the mirror limits are #906's (`keyUnionLimit`,
  `keyTagUnionTermsMax`), and unmirrored columns keep 1,000 keys.
- Analytical workloads were not measured on RAM.
