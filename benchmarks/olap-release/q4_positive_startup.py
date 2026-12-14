"""Collect both untimed Q4 observers on one retained, validated fixture."""

from argparse import ArgumentParser, Namespace
from hashlib import sha256
import json
import os
from pathlib import Path
from time import perf_counter_ns

import psycopg

from isolation import connect_engine
from run import cell


FLAGS = ("REDIS_ARROW_QUERY_STARTUP_OBSERVER", "REDIS_ARROW_POSITIVE_JOIN_PHASE_OBSERVER")
SQL_SHA256 = "2a2be89752fc917bc71e1a59168ead9d00d40c40ea0bbe646206e414b372f888"
PG_SQL_SHA256 = "323db71097a86ec5f32ed882659b297331fc770c2e356ff9d452b29bc8c747a3"
ROWS = 5
ENGINES = ("redis", "postgresql", "duckdb", "clickhouse")
SIZING_OPTION = "REDIS_ARROW_NATIVE_POSITIVE_BOUNDED_SIZING"
ORDINARY_COUNT = (
    "segment_native_positive_plan_where_ns",
    "segment_native_positive_sizing_count_ns",
    "segment_native_positive_sizing_count_calls",
)
BOUNDED_SAMPLE = (
    "segment_native_positive_sizing_samples",
    "segment_native_positive_sizing_rows",
    "segment_native_positive_sizing_plans",
    "segment_native_positive_sizing_sample_ns",
)
STARTUP_FIELDS = (
    "startup_parse_ns",
    "startup_parse_cache_hit",
    "startup_snapshot_acquire_ns",
    "startup_initial_proof_ns",
    "startup_plan_ns",
    "startup_execute_ns",
    "startup_terminal_valid_ns",
    "startup_snapshot_release_ns",
    "startup_reader_ns",
)
POSITIVE_FIELDS = (
    "segment_native_positive_bitmap_bytes",
    "segment_native_positive_prepare_ns",
    "segment_native_positive_pin_valid_ns",
    "segment_native_positive_pin_valid_calls",
    "segment_native_positive_probe_request_ns",
    "segment_native_positive_probe_body_ns",
    "segment_native_positive_probe_pages",
    "segment_native_positive_probe_commands",
    "segment_native_positive_probe_waves",
    "segment_native_positive_group_request_ns",
    "segment_native_positive_group_body_ns",
)


def require(condition, description):
    if not condition:
        raise ValueError(description)


def normalized(rows):
    require(len(rows) == ROWS, "unexpected Q4 result row count")
    return [tuple(cell(value) for value in row) for row in rows]


def main(root):
    require(all(os.getenv(flag) == "1" for flag in FLAGS), "both Q4 observer flags must be enabled")
    private = root / "private"
    results = root / "results" / "tpch"
    sql = (results / "queries" / "4.sql").read_bytes()
    require(sha256(sql).hexdigest() == SQL_SHA256, "Q4 SQL hash mismatch")
    official = [
        row
        for line in (results / "queries.jsonl").read_text().splitlines()
        if (row := json.loads(line))["query"] == "4"
    ]
    require(len(official) == 1 and official[0]["rows"] == ROWS, "missing official Q4 result")
    require(
        all(
            official[0][f"{engine}_status"] == "ok" and official[0][f"{engine}_validated_executions"] == 4
            for engine in ENGINES
        ),
        "Q4 needs four official validated executions per engine",
    )

    config = json.loads((private / "connection.json").read_text())
    pg_sql = (results / "queries" / "postgresql" / "4.sql").read_bytes()
    require(sha256(pg_sql).hexdigest() == PG_SQL_SHA256, "PostgreSQL Q4 SQL hash mismatch")
    with psycopg.connect(
        config["postgresql_uri"], options="-c default_transaction_read_only=on -c statement_timeout=7000"
    ) as pg:
        pg_rows = normalized(pg.execute(pg_sql.decode("utf-8")).fetchall())

    conn, _ = connect_engine(Namespace(private=private, engine="redis"))
    try:
        with conn.cursor() as cur:
            cur.adbc_statement.set_options(**{
                "adbc.redis.scan_transport": "arrow",
                "adbc.redis.aggregate_pushdown": "exact",
                "adbc.redis.stream_results": "false",
                "adbc.redis.arrow_compute": "true",
            })
            start = perf_counter_ns()
            cur.execute(sql.decode("utf-8"))
            executed = perf_counter_ns()
            rows = cur.fetchall()
            fetched = perf_counter_ns()
            raw = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    finally:
        conn.close()

    require(normalized(rows) == pg_rows, "Redis Q4 differs from PostgreSQL")
    fields = STARTUP_FIELDS + POSITIVE_FIELDS + ("wire_batches", "rows", "compute_rows", "ipc_bytes")
    numeric = {name: raw[name] for name in fields}
    bounded = os.getenv(SIZING_OPTION)
    require(bounded in ("0", "1"), "set the Q4 sizing option explicitly")
    numeric.update({name: raw.get(name, 0) for name in ORDINARY_COUNT})
    numeric.update({name: raw[name] for name in BOUNDED_SAMPLE})
    require(all(type(value) is int and value >= 0 for value in numeric.values()), "invalid numeric metric")
    require(numeric["startup_execute_ns"] > 0, "missing measured buffered execution")
    require(numeric["startup_initial_proof_ns"] <= numeric["startup_snapshot_acquire_ns"], "invalid proof timing")
    plan_where = numeric["segment_native_positive_plan_where_ns"]
    count_ns = numeric["segment_native_positive_sizing_count_ns"]
    count_calls = numeric["segment_native_positive_sizing_count_calls"]
    sample_calls, sample_rows, sample_plans, sample_ns = (numeric[name] for name in BOUNDED_SAMPLE)
    if bounded == "1":
        require((sample_calls, sample_rows, sample_plans) == (1, 1001, 1), "bounded Q4 sizing did not activate")
        require((plan_where, count_ns, count_calls) == (0, 0, 0), "exact Q4 sizing COUNT still ran")
        require(0 < sample_ns <= numeric["startup_execute_ns"], "invalid Q4 bounded sample timing")
    else:
        require((sample_calls, sample_rows, sample_plans, sample_ns) == (0, 0, 0, 0), "unexpected bounded sizing")
        require(0 < count_ns <= plan_where <= numeric["startup_execute_ns"] and count_calls == 1,
                "invalid Q4 advisory count timing")
    expected_native = {
        "segment_native_positive_bitmap_bytes": 74968,
        "segment_native_positive_pin_valid_calls": 9,
        "segment_native_positive_probe_pages": 180,
        "segment_native_positive_probe_commands": 23,
        "segment_native_positive_probe_waves": 6,
        "wire_batches": 7,
    }
    require(all(numeric[field] == value for field, value in expected_native.items()), "unexpected Q4 native route")
    receipt = {
        "query": "4",
        "rows": ROWS,
        "query_sha256": SQL_SHA256,
        "postgresql_query_sha256": PG_SQL_SHA256,
        "baseline_four_engine_validation": True,
        "exact_ordered_postgresql": True,
        "diagnostic_only": True,
        "observer_flags": FLAGS,
        "bounded_sizing": bounded,
        "numeric_metrics": numeric,
        "cursor_execute_ns": executed - start,
        "cursor_fetch_ns": fetched - executed,
        "full_cursor_ns": fetched - start,
        "nested_clocks": {
            "cursor_execute_ns": "startup parse, snapshot acquisition, plan, execution, terminal validation, release and reader",
            "startup_snapshot_acquire_ns": "startup_initial_proof_ns",
            "startup_execute_ns": "planWhere or bounded sample, positive prepare, explicit pin checks, probe and final group",
            "segment_native_positive_plan_where_ns": "segment_native_positive_sizing_count_ns",
            "full_cursor_ns": "cursor_execute_ns and cursor_fetch_ns",
        },
    }
    result = json.dumps(receipt, separators=(",", ":"))
    (private / f"q4-positive-bounded-sizing-{bounded}.json").write_text(result + "\n")
    print(result)


if __name__ == "__main__":
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    main(parser.parse_args().root)
