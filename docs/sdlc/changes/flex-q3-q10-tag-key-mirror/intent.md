# Intent

Requested 2026-12-04 (UTC) by the coordinating session of the user's parallel EC2 TPC-H SF1 work: make TPC-H SF1 Q3 ([#636](https://github.com/redis/redis-adbc-driver/issues/636)) and Q10 ([#658](https://github.com/redis/redis-adbc-driver/issues/658)) finish under the 60 s statement deadline on Redis Software Flex, and evaluate [#677](https://github.com/redis/redis-adbc-driver/issues/677)'s TAG mirror for integer key columns as one way to get there. Base: main `17573a06` (its `go/` tree is identical to `42ef6b47`, the build that loaded the fixture). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

In the last EC2 pass (main `681dcd68`, [ec2-flex-suites](../ec2-flex-suites/validation.md#sf1)), both queries timed out in warm-up with the same plan: `parallel_streaming_star_join` over `lineitem`. Its one dimension is `orders`, snowflaked with `customer` (and `nation` for Q10). The plan reads exact directory ranges in 23,443 chunks of 256 rows on 32 workers.

| | Q3 | Q10 |
|---|---:|---:|
| Rows processed at the deadline | 3,781,831 | 5,121,526 |
| Redis commands | 3,822,051 | 5,171,018 |
| Round-trip worker-seconds | 1,138 | 1,471 |

Questions:
- Where does the one command per fact row come from: the dimension key demand, the fact row reads, or both?
- Do batched row reads, a TAG mirror for integer keys (#677), or pushing the dimension filter cut the command count and the time?

The coordinating session later relayed the user's direction to "fix any issues": implement a validated fix, validate it against main on the host, and open a PR. A written finding remained acceptable only if no safe fix existed.

## Scope

- **Flex only.** Measured on the coordinator's EC2 fixture: Redis Software 8.8.0, Flex v2 with Search on disk, verified 4x QPF.
- **Results unchanged.** NULLs and exactness are preserved, residual predicates stay, and unsafe steps fall back.
- **Formats unchanged.** Row HASHes, descriptors and the storage protocol version don't change. New Flex indexes gain one TAG attribute per integer column. Older indexes stay valid and keep their NUMERIC plans.
- **Prototypes stay out.** Measurement prototypes stay on an unmerged branch.
