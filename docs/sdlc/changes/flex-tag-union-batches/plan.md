# Plan

2026-12-05 (base main `44424e9d`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the EC2 host with a mirrored TPC-H SF1 load (the Q3/Q10 workstream's host, loaded at #834's change, no #809 rewrite), build main `44424e9d` with `make build`.
2. Run Q5, Q9, Q2, Q7 and Q8 once each on main with SLOWLOG captured, to find the TAG unions the driver sends and their batch byte lengths.
3. Probe each large TAG fact read with the driver's per-batch pipeline, 6 batches at a time, from the DuckDB source: main's batches, #835's NUMERIC rule applied to TAG unions, and 6, 12, 24 and 48 even batches, 2 rounds in ABBA order. Check that the probe's batch byte lengths equal the captured ones.
4. From the results, choose a rule, then confirm it against main with the same probe, 4 rounds in ABBA order.
5. Implement it in `go/flex_union_batches.go`. Update the TAG batch tests, add a test of the measured shapes, show it fails with main's batching, and run `gofmt`, `go vet` and the unit-only suite.
6. Build the change on the host. Run Q5, Q7, Q8, Q3 and Q9 with the harness's single-query protocol in ABBA order against main, with QPF verified before and after.
7. Q9 was slower with the change. Repeat its ABBA in the other order (BAAB) to rule out drift.
8. It was slower again: keep main's batches over the result limit, where Q9's changed read is. Check `snapshotQueryFits` against the over-limit batches, update the tests and show they fail with the first version. Build it on the host and run Q9, Q7, Q8 and Q3 in ABBA order against main. Capture Q3's demand on main with SLOWLOG.
9. Run the Flex integration tests for TAG key mirrors and split candidates on a separate test database on the host's cluster, with verified 4x QPF, then delete it.
10. Record the results in [validation](validation.md) and open a PR that refs #636.
