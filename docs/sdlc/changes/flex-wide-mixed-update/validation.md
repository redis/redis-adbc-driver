# Validation

Merged driver baseline `0b9d049a` (#1235). All fixtures used Redis Software
8.8.0 with verified 4× QPF. RAM and 4 GiB Flex used three shards each.
The constrained Flex v2 fixture used one shard, 1 GiB total and 256 MiB RAM.

The focused corpus explicitly uses live tables. The earlier exploratory
case used a managed schema despite its live label, so its 4 GiB rejection
did not establish a live-table limitation. The live baseline succeeds on
4 GiB Flex. On 256 MiB Flex, Redis directly refuses the two function calls
before execution with `keys and arguments would exceed Lua memory limit`.

| Same live SQL on RAM and 256 MiB Flex | RAM baseline | Flex baseline | Both after the fix |
| --- | --- | --- | --- |
| UPDATE sets a 62 MiB field and clears two others | One row updated, both fields NULL | Argument admission refused, original fields intact | Same as RAM |
| Matched MERGE sets a 62 MiB field and clears another | One row updated, cleared field NULL | Argument admission refused, original fields intact | Same as RAM |

The focused comparison went from 0/2 to 2/2 matched cases with zero
infrastructure errors and no RAM outcome changes.

The broad RAM versus 4 GiB Flex pgdiff sweep matched **704 of 704** cases on
both merged main and the candidate. No RAM outcomes changed, and neither
revision reported infrastructure errors. The candidate matched a SQL error
in 148 cases.

Focused Go tests on RAM and Flex verified key and untouched field expiration,
physical removal of the NULL field, cleanup after an injected scratch failure,
and a concurrent source modification that returned SQLSTATE `40001` without
publishing the scratch copy. Unit checks cover same-slot routing and refusal
matching. The Go unit suite, `go vet ./...`, and all 49 pgdiff unit tests passed.

A native call that sends the full 62 MiB to Lua still hits the admission
limit on 256 MiB Flex. The fallback leaves the large value outside Lua.
This is the existing [MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441)
behavior. No new server-side defect surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
