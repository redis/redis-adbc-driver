# Intent

Requested 2026-12-02 (UTC) by the user ("Fix #743 here"). Base: main `7d6a4631`. Issue: [#743](https://github.com/redis/redis-adbc-driver/issues/743). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **The cost.** On Redis Software Flex, `SELECT COUNT(*) FROM <table>` on a managed (snapshot) table fetched every row's HASH to count it. Its plan was `parallel_aggregate` with directory ranges, or the serial aggregate below 2,048 rows. On the TPC-DS SF1 Flex fixture, `COUNT(*) FROM web_sales` read 719,384 rows with 719,748 Redis commands in 5.46 s.
- **Who pays it.** The OLAP harness's `--reuse-loaded` setup checks each loaded table's cardinality this way. At TPC-DS SF1 that reads about 20M rows, 21–32 minutes per setup on the local fixture. It also leaves Flex's RAM tier holding whatever was read last, so focused runs start cold.

Outcome wanted, from #743:
- When the pinned snapshot already proves the count, answer an unfiltered `COUNT(*)` from metadata, without fetching rows.
- Otherwise keep the exact row scan.
- Results stay exact. Segments that hold tombstones or superseded versions still need newest-version resolution.

Decision:
- **Prove the count only for a single published segment without an overlay.** That is a descriptor with no older segments and `SnapshotOverlay` false.
- **Why that shape is exact.** Publication keeps the overlay flag whenever its workspace wrote a tombstone. Updates, later inserts, appends and compaction all publish overlays. Acquisition validates the segment's directory and index cardinalities against the descriptor's row count. So that count is exact, from metadata only.
- **It covers the harness's case.** The harness loads each table with one Arrow ingest in mode `create`, and that publishes exactly this shape (see [validation](validation.md)).
- **Overlay counts are left for later.** They need tombstone and shadowing facts that only row reads or Search counts provide, and Search counts are treated as approximate on Flex.

Scope:
- Driver read path and documentation.
- Flex managed tables read under an ordinary statement pin. Write, partition, maintenance and operation scopes keep their paths, as do shared pins, retained work, private or owned segments, pending cleanup, and live or unmanaged tables.
- No change to stored formats, publication or the RAM (non-Flex) path. RAM already counts a non-overlay baseline with one Search aggregate.
