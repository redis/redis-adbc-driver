# Plan

2026-12-04 (base main `17573a06`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the EC2 Q5 host, profile main's Q5 with a long deadline and a per-second diagnostics timeline, and sample client and server CPU. Run the harness's single-query protocol on main.
2. Time Q5's demand as Search batches directly: main's 7 × 256 split, 6 and 12 even batches, then each batch alone with its result count. Then batches of 256, 128, 64 and 32 ranges for Q5's and Q9's `lineitem` demands, 6 at a time, as the driver sends them.
3. First version: batches of at most 32 ranges. Update the batch-count tests, run them at 256, run the unit-only suite, build it on the host, and time Q5 in ABBA order against main and the whole TPC-H SF1 suite.
4. Check the suite's slower queries in ABBA order (Q2), and Q5's and Q9's demands on a second, clean load (the Q9 workstream's host).
5. Find Q2's cost: time its `partsupp` demand alone and with its part union in every batch. Then size batches by workers and the rest of the query (`flexUnionBatchSize`), and time 256, 32 and the rule's size for Q5's, Q9's, Q7's and Q2's demands on both hosts.
6. Update the unit tests; show they fail with flat 32 and flat 256 batches; run the unit-only suite, `gofmt` and `go vet`.
7. Build the rule on the host with `make build`. Time Q5 and Q2 in ABBA order against main, then the whole TPC-H SF1 suite with main and with the rule, with QPF verified around each series.
8. Run the Flex integration tests for split candidates on a separate test database on the host's cluster, with verified 4x QPF, then delete it.
9. Merge main. Run the unit-only suite, `gofmt` and `go vet`; build new main and the merged head on the host; time Q5 and Q2 in ABBA order against new main; run the Flex integration tests again on a new test database. Update any test the merge leaves expecting main's batch sizes.
10. Merge main again (TAG key mirrors, #834): keep main's meaning for `flexUnionBatchTerms` and TAG batches, and add a fail-first test for the keyed semi-join batch size. Run the unit-only suite; on the host, time Q5 and Q2 in ABBA order against main and run the Flex integration tests again.
11. Record the results in [validation](validation.md).
