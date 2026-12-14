# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Read #906's long-union limits (`keyUnionLimit`, `longKeyUnionQuery`) and
   why key demands keep `demandTermLimit`.
2. Let `factKeySet` take key sets up to `keyTagUnionTermsMax`, bound the fact
   by `factFirstLimit` of its dimensions' `factKeyColumnLimit`, and give a
   longer fact-key demand the literal `IN` list's form (`factKeysExpr`). Skip
   the parallel dimension reader's count only for short demands.
3. Update the unit tests, and add `TestSQLStreamedJoinLongFactKeys`. Confirm
   that it fails with `main`'s fact-first code and passes with the change, on
   a local Software fixture.
4. `gofmt`, `go vet` and the unit pass.
5. On EC2, RAM only (Software, 3 shards, 4x QPF): `main` against the change
   in ABBA order. Use `o.id IN` lists of 1,000 to 16,000 keys and
   `o.cust IN` lists of 2,000 to 16,000 customers. Include the 62,500-row
   `status` filter (15,625 customers), now under the limit, and controls.
   Then run the full Software suite on the change and terminate the host.
6. Update the Joins row of `docs/driver-reference.md`.
