"""Collect one untimed Q54 receipt on an already loaded dedicated fixture."""

from argparse import Namespace
from hashlib import sha256
import json
import os
from pathlib import Path
import sys

import psycopg

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from isolation import connect_engine


SQL_SHA = "9df16b46def919530282ddb7d18fb04d30c67424153f7a3c87f3d60565d977f4"
POSTGRES_SHA = "67f626ea82858b80db59381f601cab692b6741684c2494327fa62b2014ce646f"
ENGINES = ("redis", "postgresql", "duckdb", "clickhouse")
SCAN_FIELDS = (
    "deferred_union_two_dimension_orders", "rows", "wire_batches", "ipc_bytes",
    "columnar_pages", "request_ns", "decode_ns",
)
CTE_FIELDS = (
    "depth", "plans", "runs", "rows", "materialize_exclusive_ns",
    "plan_exclusive_ns", "run_exclusive_ns",
)
SCALAR_FIELDS = ("runs", "rows", "ns")


def checked_sql(path, expected_sha):
    content = path.read_bytes()
    assert sha256(content).hexdigest() == expected_sha
    return content.decode()


def numbers(raw, prefix, fields):
    result = {field: raw[prefix + field] for field in fields}
    assert all(type(value) is int and value >= 0 for value in result.values())
    return result


def main(root):
    assert os.environ.get("REDIS_ARROW_CTE_PHASE_OBSERVER") == "1"
    assert os.environ.get("REDIS_ARROW_DEFERRED_UNION_TWO_DIMENSIONS") == "1"
    private = root / "private"
    results = root / "results/tpcds"
    sql = checked_sql(results / "queries/54.sql", SQL_SHA)
    pg_sql = checked_sql(results / "queries/postgresql/54.sql", POSTGRES_SHA)
    official = next(
        row for line in (results / "queries.jsonl").read_text().splitlines()
        if (row := json.loads(line))["query"] == "54"
    )
    assert official["rows"] == 0
    assert all(official[f"{engine}_validated_executions"] == 4 for engine in ENGINES)

    cfg = json.loads((private / "connection.json").read_text())
    pg_options = "-c default_transaction_read_only=on -c statement_timeout=25000"
    with psycopg.connect(cfg["postgresql_uri"], options=pg_options) as pg:
        pg_cursor = pg.execute(pg_sql)
        assert pg_cursor.fetchall() == []
        assert len(pg_cursor.description) == 3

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
            assert cur.fetchall() == []
            assert len(cur.description) == 3
            raw = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    finally:
        conn.close()

    scan = numbers(raw, "", SCAN_FIELDS)
    ctes = [numbers(raw, f"cte_phase_{i}_", CTE_FIELDS) for i in range(1, 4)]
    scalars = [numbers(raw, f"cte_scalar_phase_{i}_", SCALAR_FIELDS) for i in range(1, 3)]
    expected_phases = (
        scan["deferred_union_two_dimension_orders"] == 1
        and all(item["plans"] == 1 and item["runs"] == 1 for item in ctes)
        and [item["depth"] for item in ctes] == [3, 2, 1]
        and [item["rows"] for item in ctes] == [186, 0, 0]
        and all(item["runs"] == 1 and item["rows"] == 1 for item in scalars)
        and all(
            item["plan_exclusive_ns"] + item["run_exclusive_ns"] <= item["materialize_exclusive_ns"]
            for item in ctes
        )
    )
    print(json.dumps({
        "query": "54", "timed": False, "rows": 0, "columns": 3, "exact_postgresql": True,
        "sql_sha256": SQL_SHA, "postgresql_sql_sha256": POSTGRES_SHA,
        "baseline_four_engine_validation": True, "expected_phases": expected_phases,
        "phase_accounting": (
            "CTEs are in declaration order. Exclusive clocks exclude nested CTE materialization. "
            "Scalar runs are nested in CTE clocks. Arrow scan clocks are per statement and may overlap CTE and scalar clocks."
        ),
        "ctes": ctes, "scalar_cache_misses": scalars, "arrow_scan": scan,
    }, sort_keys=True))


if __name__ == "__main__":
    main(Path(sys.argv[1]))
