# Validation

The native repro used an application index with a FILTER, 16,384 indexed
documents, two 9 MiB HASHes and one existing FILTER-excluded HASH. Redis
Software 8.8.0 had verified active 4× QPF on each fixture.

| Native query | RAM | 256 MiB Flex |
| --- | ---: | ---: |
| Singleton INKEYS for each indexed 9 MiB HASH | 1 each | 0 each |
| Singleton INKEYS for a small indexed HASH | 1 | 1 |
| Singleton INKEYS for the excluded HASH | 0 | 0 |
| Match-all FT.SEARCH NOCONTENT with LIMIT 0 16385 | 16,384 | 16,384 |

The complete key replies contained both wide keys and excluded the filtered-out
HASH. Both servers rejected a 1,048,577-result request with a configured maximum
of 1,000,000 results on these fixtures. The driver asks for the expected result
count plus one slot, so that native maximum allows a proof of at most 999,999
documents on these fixtures.

On the baseline, all five new differential SQL cases succeeded on RAM and
failed on Flex with the driver's former proof limit. The cases cover a
point read, a FILTER-excluded point read, a mixed IN list, a full count and a
wildcard scan. The focused Go integration case uses two prefixes and exercises
the UPDATE read phase as well as reads.

| Differential run | Baseline matches | Candidate matches |
| --- | ---: | ---: |
| Broad SQL sweep against 4 GiB Flex | 1,006/1,011 | 1,011/1,011 |
| Focused corpus against 256 MiB Flex | 351/356 | 356/356 |
| Five boundary queries repeated with 32,768 indexed documents on 256 MiB Flex | — | 5/5 |

The full comparisons fixed the same five cases with zero regressions, RAM
changes or infrastructure errors. The broad comparison includes 153 matching
SQL errors. Focused Go integration passed on RAM and 256 MiB Flex. The Go unit
suite, Go vet and all 49 differential-runner unit tests passed.

With the RAM and Flex endpoints configured as described in the
[differential runner guide](../../../../go/pgdiff/README.md), reproduce the
five SQL cases against the original driver and the current build with
`make -C go flexdiff FLEXDIFF_ARGS='--filter unmanaged-index-proof-boundary --baseline-ref 98283553'`.

See the [intent](intent.md), [contract](spec.md) and [plan](plan.md).
