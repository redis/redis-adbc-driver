"""SF1 query comparison using unmodified released engines and upstream SQL.

Run inside a Linux client sharing an owned Software server's network namespace.
Credentials, generated data and server evidence live outside this directory.
The caller supplies a fresh dedicated database for each suite. No reset here.
"""

import argparse
import datetime
from decimal import Decimal, InvalidOperation
import importlib.metadata
import json
import math
import os
from pathlib import Path
import platform
import re
import time
import subprocess
import sys



def emit(path, value):
    with path.open("a") as out:
        out.write(json.dumps(value, default=str) + "\n")
    print(json.dumps(value, default=str), flush=True)


def cell(value):
    if value is None:
        return (0, "")
    if isinstance(value, (int, float, Decimal)):
        return (1, Decimal(str(value)))
    if isinstance(value, (datetime.date, datetime.datetime)):
        return (2, value.isoformat())
    return (3, str(value))


def equal(actual, expected):
    """Compare complete row multisets, retaining duplicates; tolerate FP rounding.

    SQL ordering with ties need not have a deterministic row order across engines.
    Numeric tolerance is 1e-7 relative and 1e-6 absolute, including decimal values.
    """
    if len(actual) != len(expected):
        return False
    left = sorted(tuple(cell(v) for v in row) for row in actual)
    right = sorted(tuple(cell(v) for v in row) for row in expected)
    return all(equal_cells(a, b) for a, b in zip(left, right))


def equal_cells(a, b):
    if len(a) != len(b):
        return False
    for x, y in zip(a, b):
        if x[0] != y[0]:
            return False
        if x[0] == 1:
            if not math.isclose(x[1], y[1], rel_tol=1e-7, abs_tol=1e-6):
                return False
        elif x != y:
            return False
    return True


def safe_error(value):
    # Engine errors can contain ATTACH SQL, including credentials and options.
    value = re.sub(r"rediss?://[^\s'\"]+", "[redacted URI]", value)
    value = re.sub(r"(?is)(?:ATTACH|CREATE\s+SECRET)\b.*", "[redacted connection SQL]", value)
    value = re.sub(r"\b\d{1,3}(?:\.\d{1,3}){3}:\d+\b", "[endpoint]", value)
    value = re.sub(r"\[[0-9a-fA-F:]+\]:\d+", "[endpoint]", value)
    value = re.sub(r"\b[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\b", "[identifier]", value)
    value = re.sub(r"\b[0-9a-fA-F]{32}\b", "[identifier]", value)
    return value


# TPC-DS customer rows are not linear above SF1: the specification's counts at
# its standard scale factors. Below SF1 DuckDB's dsdgen scales them linearly
# (10,000 at SF 0.1, 2026-11-26).
TPCDS_CUSTOMER_ROWS = {Decimal(sf): rows for sf, rows in (
    ("1", 100_000), ("10", 500_000), ("100", 2_000_000), ("300", 5_000_000), ("1000", 12_000_000),
    ("3000", 30_000_000), ("10000", 65_000_000), ("30000", 80_000_000), ("100000", 100_000_000))}


def scale_factor(value):
    """argparse type: a positive decimal scale factor, kept exact (0.1, not 0.1000000000000000055)."""
    try:
        sf = Decimal(value)
    except InvalidOperation:
        raise argparse.ArgumentTypeError(f"invalid scale factor {value!r}") from None
    if not sf.is_finite() or sf <= 0:
        raise argparse.ArgumentTypeError("scale factor must be a positive number")
    return sf.normalize()


def scale_label(sf):
    return format(sf, "f")


def scale_number(sf):
    return int(sf) if sf == sf.to_integral_value() else float(sf)


DEFAULT_SCALE_FACTOR = Decimal("0.1")


def source_path(private, suite, sf=None):
    """The DuckDB source: tpch-sf1.duckdb at SF1 (the default), tpch-sf0.1.duckdb at SF 0.1."""
    return Path(private) / f"{suite}-sf{scale_label(DEFAULT_SCALE_FACTOR if sf is None else sf)}.duckdb"


def expected_scale_rows(suite, sf):
    """The source table and row count that the scale factor fixes (#754)."""
    if suite == "tpch":
        table, rows = "supplier", 10_000 * sf
    elif suite == "ssb":
        table, rows = "supplier", 2_000 * sf
    elif sf < 1:
        table, rows = "customer", 100_000 * sf
    elif sf in TPCDS_CUSTOMER_ROWS:
        table, rows = "customer", TPCDS_CUSTOMER_ROWS[sf]
    else:
        raise ValueError(f"no verified TPC-DS customer row count for scale factor {scale_label(sf)}")
    rows = Decimal(rows)
    if rows != rows.to_integral_value():
        raise ValueError(f"scale factor {scale_label(sf)} gives a fractional {table} row count")
    return table, int(rows)


def check_scale_factor(c, suite, sf):
    """Refuse a source whose row counts do not match the scale factor the run records."""
    table, expected = expected_scale_rows(suite, sf)
    rows = c.execute(f'SELECT COUNT(*) FROM "{table}"').fetchall()[0][0]
    if rows != expected:
        raise ValueError(f"source {table} has {rows} rows, but scale factor {scale_label(sf)} has {expected}; "
                         f"pass the source's --scale-factor")
    return {"table": table, "source_rows": rows, "expected_rows": expected}


def package_version(name):
    try:
        return importlib.metadata.version(name)
    except importlib.metadata.PackageNotFoundError:
        return None


def prepare(suite, private, query_dir, sf=DEFAULT_SCALE_FACTOR):
    import duckdb

    source = source_path(private, suite, sf)
    c = duckdb.connect(str(source))
    c.execute("SET threads=4; SET memory_limit='8GB'")
    if suite in ("tpch", "tpcds"):
        c.execute(f"INSTALL {suite}; LOAD {suite}")
    if not c.execute("SHOW TABLES").fetchall():
        if suite in ("tpch", "tpcds"):
            gen = "dbgen" if suite == "tpch" else "dsdgen"
            c.execute(f"CALL {gen}(sf={scale_label(sf)})")
        else:
            ddl = (private / "ssb-tools/other_queries/create_schema_without_constraints.sql").read_text()
            c.execute(ddl)
            for (table,) in c.execute("SHOW TABLES").fetchall():
                data = private / "ssb-dbgen" / f"{table.rstrip('_')}.tbl"
                c.execute(f"COPY \"{table}\" FROM '{data}' (DELIMITER '|', HEADER false)")
        c.execute("CHECKPOINT")
    if suite == "ssb":
        calendar_rows = c.execute('SELECT COUNT(*) FROM date_').fetchone()[0]
        calendar_expected = (datetime.date(1999, 1, 1) - datetime.date(1992, 1, 1)).days
        if calendar_rows != calendar_expected:
            c.close()
            raise ValueError(f"SSB requires its fixed {calendar_expected}-row calendar at every scale; got {calendar_rows}")
    query_dir.mkdir(parents=True, exist_ok=True)
    if suite == "ssb":
        queries = [(p.stem, p.read_text()) for p in sorted((private / "ssb-tools/benchmark_queries").glob("*.sql"))]
    else:
        queries = [(str(n), sql) for n, sql in c.execute(f"SELECT * FROM {suite}_queries() ORDER BY query_nr").fetchall()]
    for n, sql in queries:
        (query_dir / f"{n}.sql").write_text(sql)
    return c, queries


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("suite", choices=["ssb", "tpch", "tpcds"])
    p.add_argument("--private", type=Path, default=Path("/private"))
    p.add_argument("--output", type=Path, default=Path("/work/results"))
    p.add_argument("--prepare-only", action="store_true")
    p.add_argument("--load-only", action="store_true")
    p.add_argument("--reuse-loaded", action="store_true")
    p.add_argument("--query")
    p.add_argument("--scale-factor", type=scale_factor, default=DEFAULT_SCALE_FACTOR,
                   help="the source's scale factor; setup checks it against the source's row counts")
    p.add_argument("--duckdb-only", action="store_true")
    p.add_argument("--include-postgresql", action="store_true")
    p.add_argument("--include-clickhouse", action="store_true")
    p.add_argument("--include-duckdb-adbc", action="store_true",
                   help="also run DuckDB SQL over the Redis ADBC attached catalog")
    p.add_argument("--phase", choices=["setup", "engine", "validate"], help=argparse.SUPPRESS)
    p.add_argument("--engine", choices=["duckdb", "redis", "duckdb_adbc", "postgresql", "clickhouse"], help=argparse.SUPPRESS)
    p.add_argument("--artifacts", type=Path, help=argparse.SUPPRESS)
    p.add_argument("--scratch", type=Path, help=argparse.SUPPRESS)
    args = p.parse_args()
    if args.duckdb_only and (args.include_duckdb_adbc or args.include_postgresql or args.include_clickhouse):
        p.error("--duckdb-only cannot include additional engines")
    if args.phase in ("engine", "validate") and not (args.query and args.engine and args.artifacts):
        p.error("engine/validation worker requires query, engine and private artifacts")
    if args.phase == "validate" and not args.scratch:
        p.error("validation worker requires local scratch storage")
    if args.prepare_only and args.load_only:
        p.error("choose prepare-only or load-only")
    return args


def setup_metadata(args, threads, worker_limit, scale_check, library, info):
    from isolation import cgroup_limit, reference_correction_metadata
    return {
        "suite": args.suite, "scale_factor": scale_number(args.scale_factor),
        "scale_factor_check": scale_check, "warmups": 1, "repeats": 3,
        "statement_timeout_seconds": 60, "platform": platform.platform(),
        "architecture": platform.machine(), "client_cpus": threads, "client_threads": threads,
        "client_memory_limit_bytes": cgroup_limit(Path('/sys/fs/cgroup/memory.max')),
        "worker_memory_limit_bytes": worker_limit,
        "worker_memory_isolation": ("per-child cgroup v2 leaf; coordinator and supervisor outside the worker limit"
                                    if worker_limit else "shared client cgroup: coordinator, supervisor and workers"),
        "duckdb_memory_limit": "8GB",
        "route": "Linux client in Redis Software server network namespace; TLS localhost",
        "table_mode": None if args.duckdb_only else "managed",
        # The wheel's version; driver_library and driver_info name the library actually loaded (#754).
        "driver_package": package_version("adbc-driver-redis"), "driver_library": library, "driver_info": info,
        "duckdb": importlib.metadata.version("duckdb"), "pyarrow": importlib.metadata.version("pyarrow"),
        "adbc_driver_manager": importlib.metadata.version("adbc-driver-manager"),
        "server": None if args.duckdb_only else json.loads((args.private / "server.json").read_text()),
        "engine_isolation": "sequential fresh processes; separate disk-backed validation",
        "engines": ["duckdb"] if args.duckdb_only else (["duckdb", "redis", "duckdb_adbc"] if args.include_duckdb_adbc else ["duckdb", "redis"]),
        "numeric_tolerance": {"relative": 1e-7, "absolute": 1e-6},
        "reference_corrections": reference_correction_metadata(args.suite),
        "ordering_validation": "row multiset (duplicates preserved); output ordering not validated",
        "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
    }


def setup(args):
    # This process always exits before any timed worker starts.
    from isolation import client_threads, driver_info, redis_library, redis_options, uses_arrow_scan, worker_memory_limit
    threads = client_threads(args.private)
    worker_limit = worker_memory_limit(args.private)
    out = args.output / args.suite
    out.mkdir(parents=True, exist_ok=True)
    events = out / "events.jsonl"
    c, queries = prepare(args.suite, args.private, out / "queries", args.scale_factor)
    try:
        scale_check = check_scale_factor(c, args.suite, args.scale_factor)
    except ValueError as exc:
        emit(events, {"event": "suite_error", "error": safe_error(str(exc))})
        c.close()
        raise
    if not args.query:
        emit(events, {"event": "prepared", "suite": args.suite, "scale_factor": scale_number(args.scale_factor),
                      "queries": len(queries)})
    if args.prepare_only:
        c.close()
        return
    r = None
    try:
        library = info = None
        if not args.duckdb_only:
            from adbc_driver_redis import dbapi
            # The library this process loads (REDIS_ADBC_LIBRARY first), not the wheel's version.
            library = redis_library()
            config = json.loads((args.private / "connection.json").read_text())
            r = dbapi.connect(config["uri"], db_kwargs={**redis_options(config),
                              "adbc.redis.statement_timeout": "1h"})
            info = driver_info(r)
        metadata = setup_metadata(args, threads, worker_limit, scale_check, library, info)
        if r is not None and uses_arrow_scan(config):
            metadata["redis_scan_transport"] = {"backend": config.get("db_kwargs", {}).get("adbc.redis.backend", "native"),
                                                "command": "ARROW.HMGET",
                                                "aggregate_pushdown": config.get("arrow_aggregate_pushdown", "none"),
                                                "module_compute": config.get("arrow_compute", False),
                                                "proof": "statement scan metrics",
                                                "diagnostics_enabled_in_timed_runs": False}
            if profile := config.get("arrow_profile"):
                settings = config["arrow_optimization_env"]
                if any(os.environ.get(name) != value for name, value in settings.items()):
                    raise ValueError("Arrow benchmark optimization environment does not match the profile")
                metadata["redis_scan_transport"].update(profile=profile, optimization_env=settings,
                                                         foreground_get=False)
        if not args.query:
            (out / "metadata.json").write_text(json.dumps(metadata, indent=2))
        tables = c.execute("SHOW TABLES").fetchall()
        for (table,) in ([] if args.query or args.duckdb_only else tables):
            start = time.perf_counter()
            count = None
            if not args.reuse_loaded:
                emit(events, {"event": "load_start", "table": table})
                reader = c.sql(f'SELECT * FROM "{table}"').to_arrow_reader(batch_size=4096)
                with r.cursor() as cur:
                    count = cur.adbc_ingest(table, reader, mode="create")
            expected = c.execute(f'SELECT COUNT(*) FROM "{table}"').fetchall()[0][0]
            with r.cursor() as cur:
                cur.execute(f'SELECT COUNT(*) FROM "{table}"')
                observed = cur.fetchone()[0]
            if observed != expected:
                raise ValueError(f"load cardinality mismatch for {table}: {observed} != {expected}")
            emit(events, {"event": "load_done", "table": table, "rows": expected,
                          "ingest_returned_rows": count, "seconds": time.perf_counter() - start})
        comparisons = [e for e in ("postgresql", "clickhouse") if getattr(args, "include_" + e, False)]
        if comparisons and not args.query:
            from comparison_adapters import load
            metadata["comparison_engines"] = load(c, args, comparisons, lambda value: emit(events, value))
            metadata["engines"] += comparisons
            if "postgresql" in comparisons:
                for correction in metadata["reference_corrections"]:
                    correction["engines"].append("postgresql")
            (out / "metadata.json").write_text(json.dumps(metadata, indent=2))
        if r is not None and not args.query:
            from flex_compaction import flex_profile
            if flex_profile(args.private):
                r.close()
                r = None
                wait_for_flex_compaction(args, c, tables, events, metadata, out)
    except Exception as exc:
        from flex_compaction import CompactionGateError
        failure = {"event": "suite_error", "error": safe_error(str(exc))}
        if isinstance(exc, CompactionGateError):
            failure["flex_index_compaction"] = exc.state
        emit(events, failure)
        raise
    finally:
        if r is not None:
            r.close()
        c.close()


def wait_for_flex_compaction(args, c, tables, events, metadata, out):
    """Flex: wait (bounded) for each loaded table's indexes to be compacted.

    Until the disk GC's first cycle a Flex index scans one entry per document
    for every NUMERIC term; timings would measure that, not the driver. The
    observation, including each index's cycles and disk keys, goes into
    metadata.json, and every query rechecks it before timing.
    """
    import flex_compaction

    columns = {table: [row[0] for row in c.execute(f'DESCRIBE "{table}"').fetchall()] for (table,) in tables}
    emit(events, {"event": "flex_compaction_wait", "tables": sorted(columns),
                  "wait_limit_seconds": flex_compaction.WAIT_SECONDS})
    state = flex_compaction.gate(args.private, columns, progress=lambda s: emit(
        events, {"event": "flex_compaction_waiting", **flex_compaction.summary(s)}))
    emit(events, {"event": "flex_compaction_ready", **state})
    metadata["flex_index_compaction"] = state
    (out / "metadata.json").write_text(json.dumps(metadata, indent=2))


def recheck_flex_compaction(args, folder):
    """Before each Flex query, confirm the setup gate passed and still holds (no wait)."""
    import flex_compaction

    metadata = folder / "metadata.json"
    recorded = json.loads(metadata.read_text()).get("flex_index_compaction") if metadata.exists() else None
    try:
        if not recorded or not recorded.get("ready") or not recorded.get("columns"):
            raise flex_compaction.CompactionGateError(
                "metadata.json has no passed Flex compaction gate; run setup (--load-only) first", {"ready": False})
        state = flex_compaction.gate(args.private, recorded["columns"], wait_seconds=0)
    except flex_compaction.CompactionGateError as exc:
        emit(folder / "events.jsonl", {"event": "flex_compaction_refused", "query": args.query,
                                       "error": safe_error(str(exc)), "flex_index_compaction": exc.state})
        raise SystemExit(f"refusing to time query {args.query}: {safe_error(str(exc))}")
    state.pop("columns", None)
    return state


def main():
    args = parse_args()
    if args.phase == "setup":
        return setup(args)
    if args.phase == "engine":
        from isolation import engine_worker
        return engine_worker(args)
    if args.phase == "validate":
        from isolation import validation_worker
        raise SystemExit(validation_worker(args))
    if not args.query:
        if (args.output / args.suite / "queries.jsonl").exists():
            raise ValueError("use a fresh output directory; do not overwrite historical results or metadata")
        from isolation import worker_leaf, worker_memory
        with worker_leaf(worker_memory(args.private), "setup") as leaf:
            subprocess.run(leaf.wrap([sys.executable, "-u", str(Path(__file__).resolve()),
                                      *sys.argv[1:], "--phase", "setup"]), check=True)
    if args.prepare_only or args.load_only:
        return
    from isolation import run_query
    folder = args.output / args.suite
    queries = sorted((folder / "queries").glob("*.sql"),
                     key=lambda p: [int(n) for n in p.stem.split('.')])
    if args.query and not (folder / "queries" / f"{args.query}.sql").is_file():
        raise FileNotFoundError("query SQL must be exported by preparation before isolated execution")
    selected = args.query
    from flex_compaction import flex_profile
    flex = not args.duckdb_only and flex_profile(args.private)
    for query in queries:
        if selected and query.stem != selected:
            continue
        args.query = query.stem
        if flex:
            args.flex_compaction = recheck_flex_compaction(args, folder)
        run_query(args)
    if not selected:
        emit(folder / "events.jsonl", {"event": "complete", "suite": args.suite})


if __name__ == "__main__":
    main()
