"""Collect untimed planning and native phases from one validated TPC-H Q11."""

from argparse import ArgumentParser, Namespace
from hashlib import sha256
import json
import os
from pathlib import Path
from time import perf_counter_ns

import psycopg

from isolation import connect_engine
from run import cell


FLAGS = ("REDIS_ARROW_QUERY_STARTUP_OBSERVER", "REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING")
SQL_SHA256 = "f313c766fac507c1204fb6f2bacd35719a61a11c0f69601302555150dddeda78"
PG_SQL_SHA256 = "ca96e1c2a7957fa42ae586bd9dabaec30c70c80d6ee8e44a837711c9a59c34b9"
ROWS = 2541
ENGINES = ("redis", "postgresql", "duckdb", "clickhouse")
JOIN_PHASES = ("startup_join_prefetch_ns", "startup_join_resolve_ns", "startup_join_readiness_ns")
PHASES = (
    "startup_parse_ns", "startup_parse_cache_hit", "startup_snapshot_acquire_ns",
    "startup_initial_proof_ns", "startup_plan_ns", "startup_execute_ns", "startup_terminal_valid_ns",
    "startup_snapshot_release_ns", "startup_reader_ns", "startup_join_plans", "startup_join_sources",
    "native_group_receive_ns", "native_group_merge_ns", "native_group_subtotal_ns", "native_group_having_ns",
    "native_group_output_ns", "request_ns", "snapshot_buffered_read_finishes",
    "snapshot_metadata_root_reads", "snapshot_metadata_bucket_pipelines", "snapshot_metadata_value_pipelines",
    "snapshot_readiness_pipelines", "snapshot_readiness_sources",
)
ROUTE = {
    "native_typed_sum_merge_plans": 1,
    "native_typed_sum_merge_groups": 3716,
    "native_typed_sum_reductions_shared": 1,
    "native_typed_sum_finish_plans": 1,
    "native_typed_sum_finish_rows": ROWS,
    "reused_grouped_having_subtotal": 1,
    "managed_table_join_plans": 1,
    "managed_table_join_build_pages": 2,
    "managed_table_join_probe_requests": 3,
    "managed_table_join_probe_pages": 10,
    "wire_batches": 2,
}


def require(condition, description):
    if not condition:
        raise ValueError(description)


def normalized(rows):
    require(len(rows) == ROWS, "unexpected Q11 result row count")
    values = [tuple(cell(value) for value in row) for row in rows]
    require(all(a[1] >= b[1] for a, b in zip(values, values[1:])), "Q11 totals are not ordered descending")
    # Equal totals have no additional order key. Validate their complete bags.
    return sorted(values)


def main(root):
    require(all(os.getenv(flag) == "1" for flag in FLAGS), "both Q11 observer flags must be enabled")
    private = root / "private"
    results = root / "results" / "tpch"
    redis_sql = (results / "queries" / "11.sql").read_bytes()
    pg_sql = (results / "queries" / "postgresql" / "11.sql").read_bytes()
    require(sha256(redis_sql).hexdigest() == SQL_SHA256, "Redis Q11 SQL hash mismatch")
    require(sha256(pg_sql).hexdigest() == PG_SQL_SHA256, "PostgreSQL Q11 SQL hash mismatch")
    official = [
        row for line in (results / "queries.jsonl").read_text().splitlines()
        if (row := json.loads(line))["query"] == "11"
    ]
    require(len(official) == 1 and official[0]["rows"] == ROWS, "missing official Q11 result")
    require(
        all(
            official[0][f"{engine}_status"] == "ok" and official[0][f"{engine}_validated_executions"] == 4
            for engine in ENGINES
        ),
        "Q11 needs four official validated executions per engine",
    )

    config = json.loads((private / "connection.json").read_text())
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
            cur.execute(redis_sql.decode("utf-8"))
            executed = perf_counter_ns()
            rows = cur.fetchall()
            fetched = perf_counter_ns()
            raw = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    finally:
        conn.close()

    require(normalized(rows) == pg_rows, "Redis Q11 differs from PostgreSQL")
    numeric = {name: raw[name] for name in (*PHASES, *JOIN_PHASES, *ROUTE)}
    require(all(type(value) is int and value >= 0 for value in numeric.values()), "invalid numeric metric")
    require(all(numeric[field] == value for field, value in ROUTE.items()), "unexpected Q11 native route")
    require(numeric["startup_join_plans"] >= 2 and numeric["startup_join_sources"] >= 6, "missing Q11 FROM planning")
    require(0 < sum(numeric[name] for name in JOIN_PHASES) <= numeric["startup_plan_ns"], "invalid Q11 join timing")
    receipt = {
        "query": "11",
        "rows": ROWS,
        "redis_query_sha256": SQL_SHA256,
        "postgresql_query_sha256": PG_SQL_SHA256,
        "baseline_four_engine_validation": True,
        "exact_postgresql_ordered_totals_ties_compared_as_bags": True,
        "diagnostic_only": True,
        "observer_flags": FLAGS,
        "numeric_metrics": numeric,
        "cursor_execute_ns": executed - start,
        "cursor_fetch_ns": fetched - executed,
        "full_cursor_ns": fetched - start,
        "nested_clocks": {
            "cursor_execute_ns": "startup parse, acquire, plan, execute, terminal handling and reader",
            "startup_snapshot_acquire_ns": "startup_initial_proof_ns",
            "startup_plan_ns": JOIN_PHASES,
            "startup_execute_ns": "native transport, receive, merge, subtotal, HAVING and output phases",
            "full_cursor_ns": "cursor_execute_ns and cursor_fetch_ns",
        },
    }
    result = json.dumps(receipt, separators=(",", ":"))
    (private / "q11-planning-observer.json").write_text(result + "\n")
    print(result)


if __name__ == "__main__":
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    main(parser.parse_args().root)
