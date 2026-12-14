# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

**Capture** (`run_query` in `benchmarks/olap-release/isolation.py`):
- Each engine worker's stderr goes to `<engine>-stderr.log` in the per-query private folder. That folder is inside the private profile and removed at the end of the query.
- Stdout still goes to `/dev/null`.

**Keep on failure.**
- **Which failures:** when the engine's status is `worker_failed`, meaning a non-zero exit, a signal, the 270-second limit, or a missing or invalid status artifact, `retain_worker_stderr` runs.
- **Empty or missing:** a 0-byte or missing file records `{"bytes": 0}` and keeps nothing.
- **Otherwise it copies the file** to a new mode-0700 folder, `failed-artifacts/<suite>-q<query>-<engine>-<UTC>-*/<engine>-stderr.log`, created the same way as the folders for failed validations.
  - Up to 1 MiB is copied whole.
  - Above that, it keeps the first and last 512 KiB (`STDERR_KEEP_BYTES`), joined by `\n[... N bytes omitted ...]\n`.
- **The record:** `<engine>_worker.stderr` = `{"retained": "failed-artifacts/<folder>/<engine>-stderr.log", "bytes": <total>, "kept_bytes": <kept>}`.
- **On an OSError:** `{"retention_error": "<Class>: <strerror>"}`.

**On success** the file is deleted, and the record has no `stderr` entry.

**Privacy.** No stderr content enters any record, event or checkpoint. Paths are relative to the profile.

**Unchanged.** Worker statuses and errors, validation and its retained artifacts, timing, and records of passing workers.

**Limitation.** A Go `c-shared` library installs no handler for a signal sent from outside the process, such as `kill -ABRT`. Such a worker exits -6 with an empty stderr. Go's own fatal errors and panics write their trace before aborting.
