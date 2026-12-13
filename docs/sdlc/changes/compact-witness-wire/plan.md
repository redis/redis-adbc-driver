# Verification plan

- Verify compact witness and text-disjunction join discovery independently,
  including truncated optional-command replies.
- Check canonical varints, fragmented replies, invalid ordinals and members,
  NULL behavior and the extremes of the signed range.
- Compare older and compact commands on Redis Software with verified active
  4× QPF. Fetch complete independent SQL results and compare wire bytes.
- Measure the compact option on canonical Q21 on dedicated Arm64 EC2. Keep
  the same sources, data, SQL, and PostgreSQL reference for the paired control.

[Intent](intent.md) · [Specification](spec.md)

## PR #1001 merge repair — 2026-12-13

Merged main at `0cf5b008` into [PR #1001](https://github.com/redis/redis-adbc-driver/pull/1001).
The text-disjunction join capability retains optional probe slot 16; compact
witness discovery uses slot 17. A name-based COMMAND INFO hook covers either,
both and neither capability, plus replies truncated before each new slot.
The regression failed for compact-only, text-only and truncated replies while
both gates read slot 16, then passed after separating them.

Validation after the repair:

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed;
  Redis-dependent integration cases skip without an endpoint.
- Focused `TestArrowModule`, `TestEncodeCompactSemiWitnessKeys` and
  `TestMergeCompactSemiWitnessReply` tests: passed.
- `cd go && env -u REDIS_URI go vet ./...`: passed.
- `make -C go build`: passed.
- `git diff --check`: passed.
- Dedicated `make -C go redis-up`: blocked because the Docker daemon is
  unavailable. No live Software/QPF verification or integration rerun is
  claimed for this repair; earlier performance evidence remains historical.
