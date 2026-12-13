# Specification

Pipeline at most four independent requests per aggregate stage and retain
the module's four-page limit per request. The grouped stage still requires
the exact mean and membership bitmap. Read each result in request order and
reuse the existing partial validation and final snapshot check.

Report request waves separately from pages. Set
`REDIS_ARROW_PREFIX_AGGREGATE_PIPELINE=0` for one request per wave.

[Intent](intent.md) · [Verification plan](plan.md)
