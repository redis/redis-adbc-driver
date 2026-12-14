"""Untimed native EXISTS sizing attribution on the verified V16 fixture."""

from argparse import ArgumentParser, Namespace
from hashlib import sha256
import json
import os
from pathlib import Path


QUERIES = {
    "10": (2, 81, 1234,
           "d4199508dbc233b3d7b877001645beeafb4699677b6efc1d7d464d653662d42b",
           "4e1ac650191234db4ba7c9eff4f99034842ab935d55ded859c294cd917c1b354"),
    "35": (100, 505, 1248,
           "0ea20c6c2e25c56d1b256aaa531318661b907d839d2925d2bb48d3345346065d",
           "5163c3888329386b6c0412e61dbda4e5b085c58de1857f5c10e0cb08a1ef342e"),
    "69": (72, 621, 1247,
           "70bf7fd5017ef9f43ee754f1da336c9fa5795c25b136efd937ec54d729ff06fb",
           "5bfd04e65d1cf954d0745ce3acc4d2a9462bb4ae4d24de8d4d976f474a151754"),
}
MODULE = "295e8390d40833419f1e1968f15ef5a687f48cfe"
FLAGS = (
    "REDIS_ARROW_JOINED_EXISTS_SIZING_OBSERVER", "REDIS_ARROW_JOINED_EXISTS_BUILD_BITMAP",
    "REDIS_ARROW_JOINED_EXISTS_BUILD_BITMAP_COUNTS", "REDIS_ARROW_PROJECTED_EXISTS_INPUT_DEMAND",
)
FIELDS = (
    "managed_table_join_build_bitmap_plans", "managed_table_join_build_bitmap_keys",
    "managed_table_join_build_bitmap_bytes", "managed_projected_joined_exists",
    "managed_table_join_plans", "managed_multi_join_plans", "managed_table_join_build_pages",
    "managed_table_join_probe_pages", "wire_batches", "request_ns", "decode_ns", "ipc_bytes",
    "joined_exists_sizing_plan_where_ns",
    *("joined_exists_sizing_leaf_" + str(leaf) + "_" + field
      for leaf in range(1, 4)
      for field in ("plan_where_calls", "plan_where_ns", "native_calls", "native_ns", "exact_set")),
)


def digest(rows):
    from run import cell

    def normalized(value):
        kind, payload = cell(value)
        if kind != 1:
            return kind, payload
        assert payload.is_finite()
        if not payload:
            return kind, (0, "0", 0)
        sign, digits, scale = payload.as_tuple()
        while digits[-1] == 0:
            digits, scale = digits[:-1], scale + 1
        return kind, (sign, "".join(map(str, digits)), scale)

    data = [[normalized(value) for value in row] for row in rows]
    return sha256(json.dumps(data, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()


def observe(root, query):
    import psycopg
    from isolation import connect_engine

    expected_rows, keys, bitmap_bytes, *hashes = QUERIES[query]
    assert all(os.environ.get(flag) == "1" for flag in FLAGS)
    private = root / "private"
    results = root / "results" / "tpcds"
    audited = root / "public-export" / "tpcds"
    provenance = json.loads((audited / "redis-postflight.json").read_text())
    assert provenance["arrow_module_source_commit"] == MODULE and provenance["tls_certificate_verification"]
    source = json.loads((audited / "source-logical-sha256.json").read_text())
    assert source["complete"] and len(source["tables"]) == 24
    records = [json.loads(line) for line in (results / "queries.jsonl").read_text().splitlines()]
    record, = (r for r in records if r["query"] == query)
    assert record["rows"] == expected_rows
    assert all(record[f"{engine}_status"] == "ok" and record[f"{engine}_validated_executions"] == 4
               for engine in ("redis", "postgresql", "duckdb", "clickhouse"))
    sql, pg_sql = [(results / "queries" / name).read_bytes()
                   for name in (f"{query}.sql", f"postgresql/{query}.sql")]
    assert [sha256(text).hexdigest() for text in (sql, pg_sql)] == hashes
    config = json.loads((private / "connection.json").read_text())
    with psycopg.connect(
        config["postgresql_uri"], options="-c default_transaction_read_only=on -c statement_timeout=25000"
    ) as pg:
        expected = pg.execute(pg_sql.decode()).fetchall()
    assert len(expected) == expected_rows
    exact = digest(expected)
    conn, client = connect_engine(Namespace(private=private, engine="redis"))
    try:
        assert client["redis_backend"] == "arrow"
        with conn.cursor() as cursor:
            cursor.adbc_statement.set_options(**{
                "adbc.redis.scan_transport": "arrow", "adbc.redis.aggregate_pushdown": "exact",
                "adbc.redis.stream_results": "false", "adbc.redis.arrow_compute": "true",
            })
            cursor.execute(sql.decode())
            actual = cursor.fetchall()
            assert len(actual) == expected_rows and digest(actual) == exact
            raw = json.loads(cursor.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    finally:
        conn.close()
    metrics = {key: raw[key] for key in FIELDS}
    assert all(type(value) is int and value >= 0 for value in metrics.values())
    assert metrics["managed_table_join_build_bitmap_plans"] == 1
    assert metrics["managed_table_join_build_bitmap_keys"] == keys
    assert metrics["managed_table_join_build_bitmap_bytes"] == bitmap_bytes
    assert metrics["managed_projected_joined_exists"] == 3 and metrics["managed_table_join_plans"] == 4
    assert metrics["joined_exists_sizing_plan_where_ns"] > 0
    for leaf in range(1, 4):
        prefix = f"joined_exists_sizing_leaf_{leaf}_"
        assert metrics[prefix + "exact_set"] == 1
        for phase in ("plan_where", "native"):
            if metrics[prefix + phase + "_calls"] == 0:
                assert metrics[prefix + phase + "_ns"] == 0
    return {"query": query, "rows": expected_rows, "diagnostic_only": True, "exact_postgresql": True,
            "ordered_result_sha256": exact, "numeric_metrics": metrics}


def main():
    parser = ArgumentParser()
    parser.add_argument("root", type=Path)
    parser.add_argument("query", choices=QUERIES)
    args = parser.parse_args()
    print(json.dumps(observe(args.root, args.query)))


if __name__ == "__main__":
    main()
