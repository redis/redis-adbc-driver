"""Read exact TPC-H Q5 once per engine on the dedicated profiling binaries."""

from argparse import Namespace
from decimal import Decimal
from hashlib import sha256
import json
import os
from pathlib import Path
import sys

import psycopg

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from isolation import connect_engine


SQL_SHA = "495def7debb02ab1def31da07fbc88b4796813b754832ce15d54a35dcb104577"
POSTGRES_SHA = "e4075f4fd745fda271e842fff48dee0f034556338101aa6b3b3c7101263194a1"
ENGINES = ("redis", "postgresql", "duckdb", "clickhouse")
EXPECTED_WORK = {
    "managed_table_join_probe_requests": 45,
    "managed_table_join_probe_pages": 180,
    "managed_table_join_build_pages": 24,
    "managed_multi_join_plans": 1,
    "managed_join_index_pages": 146,
    "managed_join_index_skipped": 377723,
    "managed_join_early_probes": 229306,
    "managed_join_parallel_batches": 0,
    "wire_batches": 7,
}
PHASE_FIELDS = (
    "samples", "pages", "queue_ns", "bind_ns", "reduce_ns", "index_ns", "gather_ns",
    "sort_ns", "secondary_ns", "sorted_rows", "lock_wait_ns", "postings_build_ns",
    "postings_builds", "driver_prepare_ns", "driver_probe_merge_ns",
)


def checked_sql(path, expected):
    query = path.read_bytes()
    assert sha256(query).hexdigest() == expected
    return query.decode()


def exact_rows(rows):
    result = []
    for label, total in rows:
        assert isinstance(label, str) and isinstance(total, (Decimal, int))
        result.append((label, Decimal(total)))
    return result


def main(root, verified_baseline):
    assert os.getenv("REDIS_ARROW_JOIN_INDEX_PHASE_OBSERVER") == "1"
    private = root / "private"
    sql = checked_sql(verified_baseline / "queries/5.sql", SQL_SHA)
    pg_sql = checked_sql(verified_baseline / "queries/postgresql/5.sql", POSTGRES_SHA)
    baseline = next(
        row for line in (verified_baseline / "queries.jsonl").read_text().splitlines()
        if (row := json.loads(line))["query"] == "5"
    )
    assert baseline["rows"] == 5
    assert all(baseline[f"{engine}_validated_executions"] == 4 for engine in ENGINES)

    cfg = json.loads((private / "connection.json").read_text())
    pg_options = "-c default_transaction_read_only=on -c statement_timeout=25000"
    with psycopg.connect(cfg["postgresql_uri"], options=pg_options) as pg:
        pg_rows = exact_rows(pg.execute(pg_sql).fetchall())

    conn, _ = connect_engine(Namespace(private=private, engine="redis"))
    try:
        with conn.cursor() as cur:
            cur.adbc_statement.set_options(**{
                "adbc.redis.scan_transport": "arrow",
                "adbc.redis.aggregate_pushdown": "exact",
                "adbc.redis.stream_results": "false",
                "adbc.redis.arrow_compute": "true",
            })
            cur.execute(sql)
            redis_rows = exact_rows(cur.fetchall())
            raw = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    finally:
        conn.close()

    assert len(redis_rows) == 5 and redis_rows == pg_rows
    work = {name: raw[name] for name in (*EXPECTED_WORK, "request_ns", "decode_ns")}
    phases = {name: raw.get("join_index_profile_" + name, 0) for name in PHASE_FIELDS}
    assert all(type(n) is int and n >= 0 for n in (*work.values(), *phases.values()))
    indexed_children = sum(phases[k] for k in (
        "gather_ns", "sort_ns", "secondary_ns", "lock_wait_ns", "postings_build_ns",
    ))
    expected = (
        all(work[name] == count for name, count in EXPECTED_WORK.items())
        and phases["samples"] == 45 and phases["pages"] == 180
        and 0 < indexed_children <= phases["index_ns"] <= phases["reduce_ns"]
    )
    digest = sha256(json.dumps(
        [(label, format(total.normalize(), "f")) for label, total in redis_rows],
        separators=(",", ":"),
    ).encode()).hexdigest()
    print(json.dumps({
        "query": "5", "timed": False, "exact_ordered_postgresql": True, "rows": 5,
        "result_sha256": digest, "sql_sha256": SQL_SHA, "postgresql_sql_sha256": POSTGRES_SHA,
        "reference_four_engine_validation": True, "expected_profile": expected,
        "route_work": work, "probe_profile": phases,
        "clock_scope": (
            "Gather, sort, secondary, lock and posting construction are nested in index work. "
            "Index work is nested in native reduction. Command and driver clocks can overlap "
            "under pipelining, so their sums are not elapsed query times or CPU samples."
        ),
    }, sort_keys=True))


if __name__ == "__main__":
    main(*(Path(arg) for arg in sys.argv[1:3]))
