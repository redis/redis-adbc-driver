# Intent

2026-12-04; base: `main` (`14ddc2a7`). Requested in a Claude Code session: "Run
only arm64 on prs and both nightly. Run the 10 distro install jobs only nightly
and on release, not on PRs." Status: proposed. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

PR runs were seen as expensive. A PR that touched a sensitive path ran:

- **Test:** 24 jobs on both architectures, about 170–190 runner-minutes per
  push.
- **Release binaries:** builds plus 10 distribution installs (5 Linux images ×
  2 architectures).

GitHub bills none of this. The repository is public and every job uses
standard hosted runners; the run timing API reports 0 billable ms, and jobs
waited at most a few seconds for a runner. The cost is runner time, not money.

## Desired outcome

- Every PR runs Test on arm64 only. Nightly, release and manual runs keep amd64
  and arm64.
- PRs skip the 10 distribution installs. Nightly runs of `main`, releases and
  manual rebuilds run all of them.

## Accepted risk

- A failure that happens only on amd64, such as a floating-point difference, or
  only on one distribution, is no longer caught before merge. It shows up in
  the next nightly run, after the change is on `main`.
- Path-based selection goes away. A PR that changes connection, TLS,
  partition or packaging code gets the same PR coverage as any other.

## Exclusions

- Release builds keep both Linux architectures and macOS on PRs; only the
  distribution installs move.
- Nothing changes in the driver, the shard layout or the per-shard fixtures.
