"""Observe the official Q19 run-in and requests with a new ADBC connection."""

from argparse import ArgumentParser, Namespace
from decimal import Decimal
from fractions import Fraction
from hashlib import sha256
import json
import os
from pathlib import Path
from time import perf_counter_ns


SQL_HASHES = (
    "341f97d1f74deb30aca2a8b0ee849772a3b0e098a06cf12266c63573cb985478",
    "f1ebdaeda5c2d871c77c56890976154df7d66a74d8d6aa11c2332f3d96e4c3c4",
)
FLAGS = ("REDIS_ARROW_QUERY_STARTUP_OBSERVER", "REDIS_ARROW_JOIN_SEARCH_CANDIDATE_PHASES",
         "REDIS_ARROW_BOUNDED_JOIN_SEARCH_COST", "REDIS_ARROW_SMALL_JOIN_COMPLETE_CANDIDATES")
ROUTE = {
    "join_search_advisory_small_calls": 1,
    "join_search_advisory_large_calls": 1,
    "join_search_complete_first_calls": 1,
    "join_search_complete_lookup_calls": 1,
    "join_search_complete_first_rows": 42,
    "join_search_complete_lookup_rows": 25,
    "bounded_join_search_cost_probes": 2,
    "bounded_join_search_cost_counts_skipped": 2,
    "small_join_complete_candidate_reads": 2,
    "small_join_complete_candidate_hits": 2,
    "wire_batches": 2, "compute_rows": 67, "ipc_bytes": 14288,
}
METRICS = (*ROUTE,
           "join_search_lookup_key_tag_hits", "join_search_lookup_key_tag_info_calls",
           "join_search_lookup_key_tag_info_ns", "rows", "request_ns", "decode_ns",
           *("startup_" + name for name in (
               "parse_ns", "parse_cache_hit", "snapshot_acquire_ns", "initial_proof_ns", "plan_ns",
               "execute_ns", "terminal_valid_ns", "snapshot_release_ns", "reader_ns")),
           *("join_search_advisory_" + role + "_ns" for role in ("small", "large")),
           *("join_search_complete_" + role + "_" + name
             for role in ("first", "lookup")
             for name in ("request_ns", "decode_ns", "directory_calls", "directory_ns", "pair_ns", "pairs")))


def scalar(rows):
    assert len(rows) == 1 and len(rows[0]) == 1
    value = rows[0][0]
    assert type(value) is Decimal and value.is_finite()
    return value


def observe(root):
    import psycopg
    from isolation import connect_engine, uses_arrow_scan

    private, results = root / "private", root / "results" / "tpch"
    raw_sql = [(results / "queries" / filename).read_bytes()
               for filename in ("19.sql", "postgresql/19.sql")]
    assert tuple(sha256(sql).hexdigest() for sql in raw_sql) == SQL_HASHES
    sql, pg_sql = (q.decode("utf-8") for q in raw_sql)
    assert all(os.getenv(flag) == "1" for flag in FLAGS)
    source = json.loads((results / "source-logical-sha256.json").read_text())
    assert source["complete"] and set(source["tables"]) == {
        "customer", "lineitem", "nation", "orders", "part", "partsupp", "region", "supplier"}
    records = [json.loads(line) for line in (results / "queries.jsonl").read_text().splitlines()]
    record, = (r for r in records if r["query"] == "19")
    assert record["rows"] == 1 and all(
        record[f"{engine}_status"] == "ok" and record[f"{engine}_validated_executions"] == 4
        for engine in ("redis", "postgresql", "duckdb", "clickhouse"))
    config = json.loads((private / "connection.json").read_text())
    assert uses_arrow_scan(config) and config.get("arrow_compute")
    assert config.get("arrow_aggregate_pushdown") == "exact"
    with psycopg.connect(
        config["postgresql_uri"], options="-c default_transaction_read_only=on -c statement_timeout=7000"
    ) as pg:
        reference = scalar(pg.execute(pg_sql).fetchall())
    assert reference == Decimal("168597.2860")
    conn, provenance = connect_engine(Namespace(private=private, engine="redis"))
    samples = []
    try:
        assert provenance["redis_backend"] == "arrow"
        for repeat in range(4):
            with conn.cursor() as cur:
                cur.adbc_statement.set_options(**{
                    "adbc.redis.scan_transport": "arrow", "adbc.redis.aggregate_pushdown": "exact",
                    "adbc.redis.stream_results": "false", "adbc.redis.arrow_compute": "true",
                })
                start = perf_counter_ns()
                cur.execute(sql)
                columns = len(cur.description)
                rows = cur.fetchall()
                elapsed_ns = perf_counter_ns() - start
                assert columns == 1 and scalar(rows) == reference
                raw = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
                numeric = {key: raw[key] for key in METRICS}
                assert all(type(value) is int and value >= 0 for value in numeric.values())
                assert all(numeric[key] == value for key, value in ROUTE.items())
                assert numeric["startup_execute_ns"] > 0
                if numeric["join_search_lookup_key_tag_info_calls"] == 0:
                    assert numeric["join_search_lookup_key_tag_info_ns"] == 0
                samples.append({"repeat": repeat, "elapsed_ns": elapsed_ns, "numeric_metrics": numeric})
    finally:
        conn.close()
    return {
        "query": "19", "diagnostic_only": True, "exact_postgresql": True,
        "fresh_client_connection": True, "server_cache_reset": False,
        "query_sha256": SQL_HASHES[0], "postgresql_query_sha256": SQL_HASHES[1],
        "normalized_rational_sha256": sha256(str(Fraction(reference)).encode()).hexdigest(),
        "samples": samples,
    }


def main():
    parser = ArgumentParser()
    parser.add_argument("root", type=Path)
    args = parser.parse_args()
    print(json.dumps(observe(args.root)))


if __name__ == "__main__":
    main()
