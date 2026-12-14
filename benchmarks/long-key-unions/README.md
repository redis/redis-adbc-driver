# Long IN lists on TAG key mirrors

[#677](https://github.com/redis/redis-adbc-driver/issues/677): on Redis Software RAM,
a literal `IN` list (or `IN` subquery, or row `IN`) longer than 1,000 keys over an
integer column with a TAG key mirror is one Search union instead of a full scan.
The change and its measurements are recorded in
[the SDLC record](../../docs/sdlc/changes/ram-long-key-unions-677/validation.md);
this directory holds the harness and the raw results.

`bench.py` (one file, Python 3.12+, `adbc-driver-manager`, `pyarrow`, `redis`):

- `load` creates `orders` (1,000,000 rows in ten Arrow appends) and `orders_s`
  (100,000 rows): `orders(id BIGINT, cust BIGINT, amount BIGINT NOINDEX, note
  VARCHAR NOINDEX)`, with `cust = (id-1) % 250000 + 1` (4 rows per customer in
  `orders`) and `amount = id * 37 % 100000`. `settle` keeps a connection open
  until background compaction leaves the indexes unchanged.
- `run` times `SELECT id, amount FROM <table> WHERE <column> IN (<n keys>)`: one
  warm-up and `--trials` timed runs per size, each trial with its own seeded random
  keys (the same in every build), every result fully fetched and checked. One more
  untimed run per size writes the driver's execution diagnostics.
- `shapes` times COUNT, SUM, a partitioned top-k, ORDER BY, GROUP BY and `cust`
  lists over `orders`, checking each result.
- `search` times raw `FT.SEARCH` TAG unions on the largest mirrored index.
- `env` prints the client's provenance. Every `run` and `shapes` record also
  carries the client OS, the driver version and `--route`.

The results in [2026-12-08](2026-12-08) were taken on a dedicated EC2
m6id.4xlarge with the default Software fixture (RAM, 3 shards, verified 4x QPF);
the client ran on Linux in the server container's network namespace (TLS to
`localhost:12000`, no Docker published port), pinned to four CPUs. Only
transactional (OLTP) cases were run.

| file | contents |
|---|---|
| `abba.jsonl` | `main` and the change, `id IN` 1,000–10,000 keys on both tables, in the order `main`, change, change, `main` |
| `count-ab.jsonl` | the change against the same tree with `longUnionFits`' count skipped |
| `limits.jsonl` | the change at its limits, and `cust` lists |
| `shapes.jsonl` | other query shapes, `main` at 2,000 keys and the change at 2,000–16,384 |
| `search.jsonl` | raw Search TAG union counts and key reads |
| `calibration.jsonl` | the prototypes' calibration runs that chose the limits |
| `env-*.json` | client provenance per build |
