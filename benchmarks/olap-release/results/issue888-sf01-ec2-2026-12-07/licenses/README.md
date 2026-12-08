# Benchmark SQL attribution

SSB original SQL comes from eyalroz/ssb-tools at commit
1414741686b32bbd70c250a4056ebf38866e6a84, under the accompanying BSD 3-Clause
license. TPC-H and TPC-DS SQL is exported by DuckDB 2.0.1's corresponding
extensions; the DuckDB license and its TPC-H dbgen license are retained here.
The SQLGlot PostgreSQL/ClickHouse translations are modified forms of those
queries. These notices also apply to SQL retained in the earlier-attempt archives.
No upstream endorsement, audited TPC result, or official TPC ranking is implied.
The driver/harness retains the repository's own licensing.

The saved streaming-reader patch derives from go-redis v9.24.1 and the
contribution linked in ../upstream/README.md. Its BSD 2-Clause license is
retained in [go-redis-LICENSE.txt](go-redis-LICENSE.txt).
