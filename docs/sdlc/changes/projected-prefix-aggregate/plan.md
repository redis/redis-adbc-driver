# Verification plan

- Check signed threshold conversion and partial-reply validation.
- Compare both gates on Redis Software with verified 4× QPF and independent
  group results including a NULL anti key.
- Use canonical TPC-H Q22 and the existing projection on dedicated Arm64 EC2.
  Record exact results, scalar and grouped page counters, decoded rows,
  IPC transfer, and end-to-end medians.

[Intent](intent.md) · [Specification](spec.md)

## PR #994 merge repair — 2026-12-13

Requested by alberttwong for [PR #994](https://github.com/redis/redis-adbc-driver/pull/994).
Starting head: `e5628ee43`; integrated main: `1e21fc43`, then `83a5451c` (PR #993 landed during verification).

- Merge current main while preserving the projected prefix reductions and the
  independent text-any command introduced on main.
- Keep text-any at optional reply index 16 and append prefix aggregation at
  index 17; a short reply must leave the absent capability disabled.
- Preserve both projected-prefix and window-sort benchmark metric exports.
- Exercise both capabilities independently, together, absent and with truncated
  replies using the command-name-based mock. Run unit checks and Go vet.
- This repair changes capability discovery and metric export only; historical
  performance evidence remains tied to its original revisions. No new server
  performance or live Redis compatibility claim is made.

Verification of the repair:

- Focused capability and prefix-aggregate Go checks passed across `./...`.
- The new independence regression fails in three cases when an isolated Go
  overlay deliberately assigns both capabilities to index 16 (prefix only,
  text-any only, and reply truncated before prefix); the actual sources pass.
- Benchmark helper discovery: 200 tests ran successfully, with 3 skips.
- `go vet ./...`, Python AST parsing of `isolation.py`, and `git diff --check`
  passed.
- Final combined-tree unit pass: `env -u REDIS_URI go test -count=1 -p 1 ./...`
  passed (root package 51.604s). Redis integration tests skip without an endpoint;
  no Redis Software integration suite was rerun for this merge repair.
