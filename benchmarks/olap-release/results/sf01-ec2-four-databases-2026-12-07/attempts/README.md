# Earlier attempts, excluded from final performance tables

These are diagnostic and historical records, not extra samples pooled into the
final run. All servers were Redis Software RAM with active verified 4x QPF;
metadata and worker records retain the actual profile.

- `truncated-calendar-attempt/ssb`: rejected source profile. The fractional SSB
  generator shortened its fixed calendar to 255 rows. Even matching engine
  outputs do not make this a valid SSB comparison. The accepted fixture uses
  the full 2,557-row 1992–1998 calendar. No final data comes from this attempt.
- `adapter-attempt-01/tpch`: initial complete pass, including PostgreSQL COPY
  terminal-semicolon errors on Q1/Q2 and ClickHouse Decimal-division mismatch
  on Q8. These were harness/dialect issues, not Redis failures.
- `adapter-attempt-01/tpcds`: partial pass before dialect corrections; interrupted
  to keep its failures separate from the corrected pass.
- `adapter-attempt-02/tpcds`: partial pass before the full ClickHouse compatibility
  preflight. It includes Decimal/NULL/statistical and alias-resolution issues.
  The preflight reused that attempt's dialect-export directory, so original
  executed dialect SQL is **not available for this attempt**. Only the unchanged
  upstream SQL is archived here; do not treat later preflight translations as
  this attempt's executed SQL. Original query records are retained unchanged.
- `accepted-profile-01/ssb` and `/tpch`: earlier complete, fully validated passes
  before the final common ClickHouse NULL/qualification profile and additional
  result-hash/CPU/memory provenance were frozen. Not pooled with final timings.

Each retained query record is unchanged harness output. SQL snapshots, where
available, are stored in `queries.tar.gz`; `queries.sha256` lists the individual
SQL file digests. Extract into a temporary directory to inspect them. The final
run's source and executed SQL remain directly readable in the main suite folders.
Private setup/transport errors and raw failed result files remain private.
