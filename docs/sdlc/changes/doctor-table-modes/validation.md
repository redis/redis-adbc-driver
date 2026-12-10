# Validation: doctor table modes

Date: 2026-12-09. Base: `5349bcc`; results apply to the local working-tree change.
Scope: [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Environment

macOS 26 (Darwin 25.6.0) arm64 client; Python 3.14.10, adbc-driver-manager
1.13.0, pyarrow 26.0.1, pytest 9.2.0. Native library from `make -C go build`
at the base commit. Server: a dedicated Redis Software 8.8.0 fixture from
`make -C go redis-up` (3 shards, Search, TLS, `default` ACL user, QPF and
noeviction verified by the setup script), Compose project `adbc-doctor-modes`,
reached through Docker published ports. It was removed after the runs.

## Executed checks

- Before the fix, `pytest -q python/tests/test_doctor.py` without `REDIS_URI`:
  **14 failed, 16 passed, 3 skipped**. The failures were the new cases: mode
  options, CLI `--mode`, and the Flex/existing-index hints (the old output
  printed "Redis Flex is unsupported").
- After the fix, without `REDIS_URI`: **30 passed, 3 skipped** (the live test
  for each mode). With the fixture's `REDIS_URI`: **33 passed**, no skips.
- Live CLI runs (`doctor --ca-file … [--mode …] [--check-manifests]` with
  temporary manifests in `ADBC_DRIVER_PATH`). All results matched expectations:
  - Fresh database with an application index created before any driver connection:
    default doctor exited 1 with the new "Search indexes but no driver catalog …
    --mode live or --mode unmanaged" hint. Before the fix, that error fell
    through to "Search is unavailable". `--mode live --check-manifests` then
    exited 0, and so did the managed and unmanaged runs after it.
  - After `FLUSHALL`, the same with `--mode unmanaged` first: exit 0, and a
    foreign-index connection then listed **no** `redis_foreign` tables, so
    doctor registered no application index.
  - Database with a managed table, a `redis-adbc live register` table, an
    unmanaged `adopt` table and a `redis_foreign` registration: all three modes
    exited 0 with `--check-manifests`; each mode's own connection read its
    table (2, 3, 3 and 1 rows).
  - `--offline --mode live` and `--mode shared` exited 2.
  - No run printed the fixture password.
- `mkdocs build --strict` after `scripts/prepare_docs.py`, then
  `scripts/check_docs.py`: passed (45 HTML pages). Change-record links checked;
  `git diff --check` and `py_compile` of the changed scripts passed.

## Limits

- Not run: `scripts/check_install_doctor.py` (it needs the release's
  software-partition TLS fixture), Flex, the OSS Cluster API, Redis Cloud and
  restricted per-mode ACL users. The Flex hints are covered by unit tests only.
- The `redis_live` managed-schema refusal was not reproduced: SQL refuses
  `CREATE SCHEMA redis_live` ("read-only"), and a raw `SADD` to
  `adbc:{meta}:schemas` did not reach the snapshot-scoped check. The docs make no
  claim about it.
- No CI run, human review or release is asserted.
