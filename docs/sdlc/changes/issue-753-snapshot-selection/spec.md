# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

**Selection** (`scripts/ci_go_suites.py`):
- `select_suite(inventory, "snapshot", fixture_tests)` keeps a test when its name contains `Snapshot` or it is in `fixture_tests`. The ordinary suite is still every test.
- On a snapshot shard, `run_shard` maps each package to its directory with `go list -f '{{.ImportPath}}\t{{.Dir}}' ./...` (with the same `REDIS_*`-free environment as discovery), then `package_fixture_tests` scans each package's `*.go` files.
- **The scan** (`go_declarations`, `snapshot_fixture_tests`):
  - A tokenizer drops comments and keeps strings (raw, interpreted and rune literals) apart from identifiers, so braces and names inside them do not count.
  - A top-level declaration starts at `func`, `var`, `const`, `type` or `import` when it is first on its line at depth 0, which gofmt guarantees. A method is keyed by its bare name. A grouped `var`, `const` or `type` shares its references between the names it declares.
  - A declaration whose strings include exactly `REDIS_SNAPSHOT_URI` is a seed. Any declaration that uses the identifier of one that reaches a seed reaches it too: calls, helper chains, closures, function values in tables and methods. Reached `Test`, `Example` and `Fuzz` functions are selected.
  - Method and group keys can only add tests, never drop one.

**Run-time check:**
- `run_shard` flags a top-level result `snapshot_fixture_skip: true` when it, or one of its subtests, printed `REDIS_SNAPSHOT_URI` and then skipped. Only the flag is kept, never the output.
- `verify_reports` fails, naming the tests, when an ordinary-shard result has that flag and no snapshot shard selected the test.

**Workflow:** no change to `test.yml`; the snapshot job already runs `ci_go_suites.py run --suite snapshot`.

**Timings:** the new tests have no entry in `ci_go_timings.json` and get the 0.25 s default until a CI run measures them.

**Timings refresh:** `ci_go_suites.py timings --reports DIR [DIR ...] --source-run URL --description TEXT` rewrites `ci_go_timings.json`. Each directory holds one architecture's downloaded shard reports and must pass `verify_reports`, so a failed or incomplete run can't become the source. For each suite it keeps the maximum top-level seconds per test name across the directories, rounded to hundredths, and omits tests under one second, which keep the default weight.
