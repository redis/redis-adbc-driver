# Spec

## Contract

- **Options.** Each of these is a statement, connection and database option. A statement starts from its connection's value, and a connection from the database's as it was when the connection opened, as `adbc.redis.execution_diagnostics_file` does.
  - `adbc.redis.execution_diagnostics_stages`: an integer from 0 (off, the default) to 1000. Other values are refused with `InvalidArgument`. Statements also accept it through `SetOptionInt`.
  - `adbc.redis.execution_heap_profile_dir`: a directory, `""` (off) by default. An existing non-directory is refused with `InvalidArgument`.
- **Stage history.** With stages N > 0 and a diagnostics file, every plan the execution sets ends the current stage. The file adds:
  - `stages`: at most N entries, oldest first, the current stage last. Each entry has `stage` (from 1), `current`, `plan` (the plan the file already records), and `phase`, `elapsed_seconds`, `processed_rows`, `matched_rows`, `redis_commands` and `connection_read_bytes`. For an ended stage these are the values when the next plan replaced it.
  - `stages_dropped`: how many older stages did not fit.
  - Plans set concurrently become consecutive stages. A stage change and the plan's replacement happen under one lock, so no stage is skipped or recorded twice. The final snapshot's current stage is the top-level `plan`; a running snapshot reads the two separately and can catch them one stage apart.
- **Heap profiles.** With a heap directory, an execution:
  - creates the directory (mode 0700);
  - writes a gzipped pprof heap profile `<start UTC>-<pid>-<sequence>.heap-NNNN.pb.gz` every 10 sampler ticks (10 s), numbered from 0001;
  - removes its profile 30 numbers back, so at most 30 periodic profiles remain;
  - writes `….heap-final.pb.gz` when it ends.
  - Its diagnostics file, if any, records the name pattern as `heap_profiles`. A heap directory without a diagnostics file still writes profiles and no JSON.
- **Failures and privacy.** Files are replaced atomically with owner-only permissions. A file or directory failure never changes the query outcome. Profiles hold call stacks and sizes. Stages hold only plans the file already records.
- **Off by default.** Without either option, the diagnostics file is unchanged and no other file is written.
- **Harness.** The OLAP harness reads `redis_execution_diagnostics_stages` (1–1000) and `redis_execution_heap_profile_dir` (an absolute path) from its private profile and rejects malformed values before any engine runs.
  - It sets them on the direct route's warm-up statement, and as `ATTACH` options when `duckdb_adbc_execution_diagnostics` is on.
  - Profiles go to `<dir>/<suite>/<query>/<engine>/`.
  - Public records keep stages reduced like `plan`, `stages_dropped`, a `heap_profiles` boolean and a profile count, never the path.
  - An older driver's refusal leaves the query running, with diagnostics and without the aids.

## Checks

- Go unit tests (`execution_diagnostics_extras_test.go`):
  - default off;
  - the stage bound, dropped count and ended-stage counters;
  - concurrent plans;
  - the periodic profile bound, removal of the oldest, gzip format, owner-only mode and final profile;
  - heap profiles without a diagnostics file;
  - an unusable heap directory;
  - option values.
- Go integration (`TestExecutionDiagnosticsAidsOptions`, snapshot shards):
  - database → connection → statement precedence;
  - `SetOptionInt`;
  - a UNION ALL recorded as at least two stages;
  - a statement-only heap directory;
  - a new connection restarting from the database's values.
- Harness unit tests (`test_diagnostics.ExecutionAidsTests`):
  - sanitization and leaks;
  - profile validation before any engine;
  - the direct warm-up;
  - the DuckDB-over-ADBC `ATTACH`;
  - an older driver's refusal on both routes.

## Risks

- **Profiles cover the whole process.** Concurrent executions appear in one another's profiles. Documented.
- **Directories are not cleaned up.** The 30-profile bound is per execution, as diagnostics directories already are. Documented.
- **Stage cost.** Each stage change marshals one small JSON object while holding a short lock; this happens only when the option is on.
