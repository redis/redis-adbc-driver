# Specification

Date: 2026-12-08. Source: `b627263`. Status: implemented.
[Intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

- `docs/duckdb.md` starts with a "Choose an extension" section
  (`#choose-an-extension`): a table comparing what each extension is, how it is
  installed and versioned, its SQL, reads and writes, and one paragraph on when
  to use each. Columnar's untested `adbc` extension is named there as a third,
  separate extension.
- A `## redis_adbc` section holds the extension's description and its existing
  registry-status record, unchanged in substance. Its example is inline code, so
  the guide's first two fenced `sql` blocks, which `guide_checks.check_duckdb`
  runs, remain the two `adbc_scanner` examples.
- A `## adbc_scanner` section holds the setup pointer, telemetry opt-out,
  examples and caveats. The partitioned-reads, driver-loading and rerun headings
  become its subsections, keeping their anchors. The CI provenance paragraph
  moves into "Rerun the guide SQL".
- `setup.md`, `integration-installation.md`, `integrations/README.md` and
  `driver-reference.md` name both extensions the same way and link to
  `duckdb.md#choose-an-extension`. The reference says `redis_adbc_scan` where it
  said "the scanner".
- The comparison table matches the released extensions: it does not list
  `redis_adbc` bound parameters.

## Acceptance

- `mkdocs build --strict` and `scripts/check_docs.py` pass.
- The first two fenced `sql` blocks of `docs/duckdb.md` are byte-identical to
  those on `b627263`.
- Every in-repository link to a `duckdb.md` anchor resolves.
- `git diff --check` is clean.
