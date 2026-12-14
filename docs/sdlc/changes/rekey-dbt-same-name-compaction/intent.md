# Intent

2026-12-02; base `d76ee305` (main). Requested while validating
[#788](https://github.com/redis/redis-adbc-driver/pull/788): one full RAM run of the Go suite
failed only `TestSQLRekeyDbtPattern`, with `renaming to the same name moved the rows from
"…:rows:4e33…:" to "…:rows:cb5a…:"`. The test then passed 5 of 5 times alone. Status: local
test-only change, not released. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

The test's last check reads the table's head-segment prefix (`tableNames`, which is
`meta.prefix()`), runs `ALTER TABLE it_rk_model RENAME TO it_rk_model`, and reads it again. At
that point the table has four segments: the renamed base and the INSERT, UPDATE and DELETE
deltas. Four is the background compaction trigger. When a compaction install landed between the
two reads, it replaced the head segment and the check failed. The rename itself had changed
nothing.

The "keys under the base after writes" check in the same loop was exposed to the same cause. If
compaction installed, and the reaper reclaimed the base before the count, the count was 0
instead of 4.

The goal is a test that checks the real contract on every run: a same-name rename moves no rows,
and the deltas leave the renamed base unchanged. The checks must not depend on when background
compaction runs. There are no driver code changes, no assertion is weakened, and no skip is
added. Out of scope: other sessions or processes running compaction on the same database
(suites need a dedicated database).
