# Plan: doctor table modes

Date: 2026-12-09. Source: `5349bcc` plus this change. Status: local work complete.
Inputs: [intent](intent.md), [spec](spec.md). Evidence: [validation](validation.md).

## Files and order

1. `python/tests/test_doctor.py`: add failing cases first: per-mode options on
   both connection paths, mode on every discovery query, CLI validation, the
   three new hints and the no-"Flex is unsupported" rule. Parametrize the live
   discovery test over the three modes.
2. `python/adbc_driver_redis/doctor.py`, `__main__.py`: mode table, `--mode`
   flag, mode-specific hints and the OK line's mode label.
3. `scripts/check_install_doctor.py`: live and unmanaged mode checks on the
   release fixture.
4. `docs/setup.md`, `python/README.md`: document `--mode`; correct the Flex
   statement to match [Redis Flex](../../../redis-flex.md).
5. Verify on a dedicated Software fixture: each mode on an empty database, on a
   database holding all three modes, and the two mode-specific refusals.
6. Follow-up checks requested in this chat: restricted users per mode on RAM,
   Cluster API and Flex; live writes, registration and Arrow ingestion with
   restricted users; a `redis_live` schema created by v0.0.29. Add hints for the
   Cluster API topology refusal and the legacy schema, then document every
   missing grant or behavior in the user guides.
7. Further follow-ups requested in this chat: named live schemas, MERGE,
   `live evolve`/`resume`, Arrow `create_append`/`replace` and unmanaged SQL
   writes with restricted users on RAM; every mode on an approved, temporary
   Redis Cloud Pro database, deleted afterwards. Add the noeviction hint the
   Cloud run exposed, the reserved schema names and the missing grants.

## Review

Not reviewed by a human. No CI run, release or approval is asserted.
