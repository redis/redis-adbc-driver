"""Compare native and Arrow scans on the same loaded Redis Software fixture."""

import argparse
import hashlib
import json
import statistics
import time
from pathlib import Path

from isolation import client_threads, redis_library, redis_options
from run import DEFAULT_SCALE_FACTOR, cell, equal_cells, source_path


def normalize(rows):
    return sorted(tuple(cell(value) for value in row) for row in rows)


def fetch(conn, sql, transport):
    with conn.cursor() as cur:
        cur.adbc_statement.set_options(**{
            "adbc.redis.scan_transport": transport,
            "adbc.redis.aggregate_pushdown": "none",
            "adbc.redis.stream_results": "false",
        })
        start = time.perf_counter()
        cur.execute(sql)
        columns = len(cur.description)
        rows = cur.fetchall()
        elapsed = time.perf_counter() - start
        metrics = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
    return columns, rows, {"seconds": elapsed, "scan_metrics": metrics}


def compare(conn, source, path, repeats):
    sql = path.read_text()
    reference_cursor = source.execute(sql)
    expected_columns = len(reference_cursor.description)
    expected_rows = normalize(reference_cursor.fetchall())

    def validated_fetch(transport):
        columns, rows, result = fetch(conn, sql, transport)
        observed = normalize(rows)
        if columns != expected_columns or len(observed) != len(expected_rows) or any(
            not equal_cells(actual, expected) for actual, expected in zip(observed, expected_rows)
        ):
            raise ValueError(f"{path.stem} using {transport} differs from DuckDB")
        return result

    warmup = {mode: validated_fetch(mode) for mode in ("native", "arrow")}
    samples = {"native": [], "arrow": []}
    for repeat in range(repeats):
        order = ("native", "arrow") if repeat % 2 == 0 else ("arrow", "native")
        for mode in order:
            samples[mode].append(validated_fetch(mode))
    medians = {mode: statistics.median(x["seconds"] for x in runs) for mode, runs in samples.items()}
    return {
        "query": path.stem,
        "query_sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
        "rows": len(expected_rows),
        "columns": expected_columns,
        "warmup": warmup,
        "samples": samples,
        "medians_seconds": medians,
        "arrow_time_change_percent": (medians["arrow"] / medians["native"] - 1) * 100,
        "arrow_pages_in_every_execution": all(
            sample["scan_metrics"]["hmget_pages"] + sample["scan_metrics"]["hgetall_pages"] > 0
            for sample in [warmup["arrow"], *samples["arrow"]]
        ),
    }


def main():
    import duckdb
    from adbc_driver_redis import dbapi

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("suite", choices=("ssb", "tpch", "tpcds"))
    parser.add_argument("--private", type=Path, required=True)
    parser.add_argument("--queries", type=Path, required=True)
    parser.add_argument("--query", action="append", required=True)
    parser.add_argument("--repeats", type=int, choices=(2, 4, 6), default=4)
    args = parser.parse_args()
    config = json.loads((args.private / "connection.json").read_text())
    expected_server = json.loads((args.private / "server.json").read_text())
    if expected_server["query_performance_factor"] != {"active": True, "scaling_factor": 4}:
        raise ValueError("fixture must have verified 4× QPF")
    paths = []
    for query in args.query:
        if not all(part.isdecimal() for part in query.split(".")):
            parser.error("--query requires a query number")
        paths.append(args.queries / f"{query}.sql")

    with dbapi.connect(config["uri"], db_kwargs=redis_options(config)) as conn, duckdb.connect(
        str(source_path(args.private, args.suite, DEFAULT_SCALE_FACTOR)), read_only=True
    ) as source:
        source.execute(f"SET threads={client_threads(args.private)}")
        result = {
            "suite": args.suite,
            "scale_factor": float(DEFAULT_SCALE_FACTOR),
            "driver_library": redis_library(),
            "comparison": "same binary, host, loaded data and SQL",
            "aggregate_pushdown": "none",
            "stream_results": False,
            "timed_runs_per_profile": args.repeats,
            "validation": "every full result against the local DuckDB reference",
            "queries": [compare(conn, source, path, args.repeats) for path in paths],
        }
        print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
