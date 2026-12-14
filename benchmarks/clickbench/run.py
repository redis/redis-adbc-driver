"""Run the official ClickBench queries through ADBC against Redis.

Dependencies: pyarrow, redis, adbc-driver-manager. Requires a separate
ClickBench checkout and the official hits_compatible/hits.parquet file.
"""
import argparse
import datetime
from contextlib import closing, contextmanager
import hashlib
import ipaddress
import json
import math
import os
import platform
from pathlib import Path
import re
import subprocess
import sys
import time
from urllib.parse import urlsplit
import uuid

import adbc_driver_manager.dbapi as dbapi
from storage import driver_options, storage_mode
import pyarrow as pa
import pyarrow.compute as pc
import pyarrow.parquet as pq
import redis

from loading import ingest_batches
from stream_loading import ingest_streams, row_group_assignments, StreamWriter
from stream_validation import validate_managed_stream
from isolation import check_isolation, resolve_memory_limit, run_isolated
from progress import progress_path, execution_path, annotate_failure
import software_api

FULL_ROWS = 99_997_497
HERE = Path(__file__).resolve().parent


def commit(path):
    marker = Path(path) / "SOURCE_COMMIT"
    if marker.exists():
        return marker.read_text().strip()
    return subprocess.check_output(
        ["git", "-C", str(path), "rev-parse", "HEAD"], text=True
    ).strip()


def arrow_schema(ddl):
    types = {"BIGINT": pa.int64(), "INTEGER": pa.int32(),
             "SMALLINT": pa.int16(), "TEXT": pa.string(),
             "VARCHAR": pa.string(), "CHAR": pa.string(),
             "TIMESTAMP": pa.timestamp("us"), "DATE": pa.date32()}
    fields = []
    for line in ddl.splitlines():
        match = re.fullmatch(
            r"\s*(\w+)\s+(\w+)(?:\(\d+\))?(\s+NOT NULL)?[,]?\s*", line
        )
        if match and match[2].upper() in types:
            fields.append(pa.field(match[1], types[match[2].upper()],
                                   nullable=not bool(match[3])))
    if len(fields) != 105:
        raise ValueError(f"Expected 105 ClickBench columns, found {len(fields)}")
    return pa.schema(fields)


def convert_batch(batch, schema):
    """Decode the official Parquet's epoch-day dates and epoch-second timestamps."""
    if set(batch.schema.names) != set(schema.names):
        raise ValueError("Parquet columns differ from the official ClickBench schema")
    columns = []
    for field in schema:
        values = batch.column(batch.schema.get_field_index(field.name))
        if pa.types.is_date(field.type) and pa.types.is_integer(values.type):
            values = pc.cast(pc.cast(values, pa.int32()), pa.date32())
        elif pa.types.is_timestamp(field.type) and pa.types.is_integer(values.type):
            values = pc.cast(pc.multiply_checked(pc.cast(values, pa.int64()),
                                                1_000_000), field.type)
        values = pc.cast(values, field.type, safe=True)
        if not field.nullable and values.null_count:
            raise ValueError(f"NULL values in required column {field.name}")
        columns.append(values)
    return pa.RecordBatch.from_arrays(columns, schema=schema)


def source_batches(parquet, schema, batch_size, rows, retained=0):
    """Read exactly the requested source prefix, skipping verified retained rows."""
    offset = 0
    for batch in parquet.iter_batches(batch_size=batch_size):
        start = max(0, retained - offset)
        end = min(batch.num_rows, rows - offset)
        offset += batch.num_rows
        if start < end:
            yield convert_batch(batch.slice(start, end - start), schema)
        if offset >= rows:
            break


def ingest_batch(batch):
    # The official PostgreSQL DDL uses unquoted identifiers, which SQL folds
    # to lowercase. Arrow ingestion matches exact catalog column names.
    return batch.rename_columns([name.lower() for name in batch.schema.names])


def save(path, result):
    temp = path.with_suffix(".tmp")
    temp.write_text(json.dumps(result, indent=2) + "\n")
    temp.replace(path)


def validate_placement(placement):
    """Require verified Cloud placement for both the database and runner."""
    for key in ("provider", "region", "az"):
        database = placement["database"].get(key)
        runner = placement["runner"].get(key)
        if not database or database != runner:
            raise ValueError(f"Database and runner must share a verified {key}")
    for surface in ("database", "runner"):
        if not placement[surface].get("evidence"):
            raise ValueError(f"Missing placement evidence for {surface}")
    return placement


def deployment_uri(deployment, environment, allowed_hosts=()):
    """Keep Cloud the default; self-hosted and Software modes seed Redis from this host."""
    local = deployment in ("self-hosted", "software")
    variable = "REDIS_URI" if local else "REDIS_CLOUD_URI"
    uri = environment.get(variable)
    if not uri:
        raise ValueError(f"Set {variable} for the selected deployment")
    endpoint = urlsplit(uri)
    host = endpoint.hostname or ""
    if endpoint.scheme not in ("redis", "rediss"):
        raise ValueError("Redis URI must use redis:// or rediss://")
    if local:
        if host not in ("127.0.0.1", "::1", "localhost"):
            if host not in allowed_hosts or not ipaddress.ip_address(host).is_private:
                raise ValueError("Self-hosted mode requires loopback or a verified private primary")
    elif not host.endswith((".redis-cloud.com", ".redislabs.com", ".db.redis.io", ".cloud.rlrcp.com")):
        raise ValueError("REDIS_CLOUD_URI must use a Redis Cloud endpoint")
    return uri


def index_status(client, name):
    """Check every coordinator's global count; do not sum replicated replies."""
    targets = client.get_primaries() if isinstance(client, redis.RedisCluster) else [None]
    documents, indexing = [], 0
    for node in targets:
        options = {"target_nodes": node} if node is not None else {}
        reply = client.execute_command("FT.INFO", name, **options)
        index = reply if isinstance(reply, dict) else dict(zip(reply[::2], reply[1::2]))
        documents.append(int(index.get(b"num_docs", index.get("num_docs"))))
        indexing += int(index.get(b"indexing", index.get("indexing")))
    return documents, indexing


def loader_options(uri, storage, statement_timeout):
    """Options for the loading/validation connections (not timed query trials).

    The driver's managed statement deadline defaults to 15 minutes, shorter
    than one long append of millions of rows plus index population on Flex.
    """
    if statement_timeout < 0 or not math.isfinite(statement_timeout):
        raise ValueError("Load statement timeout must be finite and nonnegative (0 is unlimited)")
    return {"uri": uri, **driver_options(storage), "adbc.redis.aggregate_pushdown": "exact",
            "adbc.redis.statement_timeout": f"{statement_timeout:g}"}


def skip_repeats(policy, first_trial):
    """Under the first-trial timeout policy, a query-deadline trial 1 skips trials 2 and 3."""
    return bool(policy and first_trial.get("trial") == 1
                and first_trial.get("error_type") == "QueryDeadline")


REUSE_IDENTITY = ("storage", "requested_rows", "driver_commit", "driver_binary_sha256",
                  "upstream_commit", "schema_sha256", "arrow_schema_sha256", "source_fingerprint")


def published_load(previous, current):
    """The recorded load that a run may reuse instead of ingesting again.

    Only a managed-streams load that published every requested row qualifies;
    the reusing run still executes the full membership/sample validation
    before timing. An uncertain or partial stream is never reused.
    """
    metadata = previous["metadata"]
    if metadata.get("load_strategy") != "managed-streams":
        raise ValueError("Only managed-streams loads can be reused")
    for key in REUSE_IDENTITY:
        if metadata.get(key) != current.get(key):
            raise ValueError(f"Reused load {key} differs")
    if previous["trials"] or metadata.get("cleaned_up") or metadata.get("preserve_owned_data"):
        raise ValueError("Reused load must be untimed, retained and fully acknowledged")
    stream = metadata.get("stream_load") or {}
    workers = stream.get("workers") or []
    rows = metadata["requested_rows"]
    if (stream.get("acknowledged_rows") != rows or metadata.get("loaded_rows") != rows or not workers
            or any(w.get("phase") != "published" or not w.get("worker_finished") or w.get("cancel_requested")
                   for w in workers)
            or sum(w.get("acknowledged_rows", 0) for w in workers) != rows):
        raise ValueError("Reused load did not publish every requested row")
    if not re.fullmatch(r"clickbench_[a-f0-9]{12}", metadata.get("namespace", "")):
        raise ValueError("Invalid benchmark namespace")
    return {"namespace": metadata["namespace"], "rows": rows,
            "publication_seconds": max(w["publication_ack_seconds"] for w in workers),
            "source_complete_seconds": max(w["source_complete_seconds"] for w in workers)}


def system_label(deployment, storage):
    if deployment == "software":
        return "Redis Software Flex + Redis ADBC" if storage == "flex" else "Redis Software + Redis ADBC"
    return "Redis Cloud + Redis ADBC" if deployment == "cloud" else "Self-hosted Redis + Redis ADBC"


def cleanup_allowed(requested, metadata):
    """Unknown publication outcomes retain owned data for explicit inspection."""
    return bool(requested and not metadata.get("preserve_owned_data", False))


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--upstream", type=Path, required=True)
    ap.add_argument("--parquet", type=Path, required=True)
    ap.add_argument("--deployment", choices=("cloud", "self-hosted", "software"), default="cloud",
                    help="Self-hosted and software require a loopback or verified private seed (REDIS_URI); "
                         "software also verifies the database through the Redis Software management API")
    ap.add_argument("--rows", type=int, default=100_000,
                    help="Pilot row limit; use 99997497 for the full benchmark")
    ap.add_argument("--storage", choices=("ram", "flex"),
                    help="Default: flex for full scale, ram for smaller fixtures")
    ap.add_argument("--hash-source", action="store_true",
                    help="Record full Parquet SHA-256 before the load timer (extra complete file read)")
    ap.add_argument("--batch-size", type=int, default=10_000)
    ap.add_argument("--load-workers", type=int, default=1,
                    help="Independent ADBC append connections (default 1; managed streams support at most 4)")
    ap.add_argument("--load-strategy", choices=("batches", "managed-streams"), default="batches",
                    help="managed-streams: one long append per worker, bounded row-group input")
    ap.add_argument("--load-validation-memory-mib", type=int, default=256)
    ap.add_argument("--load-validation-temp-mib", type=int, default=4096)
    ap.add_argument("--load-validation-timeout", type=float, default=1200)
    ap.add_argument("--load-validation-temp-directory", type=Path)
    ap.add_argument("--load-statement-timeout", type=float, default=21600,
                    help="Managed statement deadline in seconds for loading and load validation "
                         "(driver default 900; 0 is unlimited). Query trials keep --query-timeout")
    ap.add_argument("--load-prefetch", action="store_true",
                    help="Also overlap preparation and writes with a single worker")
    ap.add_argument("--machine", required=True,
                    help="Cloud provider/region, RAM, shards, QPF, client location")
    ap.add_argument("--placement", type=Path, required=True,
                    help="Verified database and runner provider/region/AZ JSON")
    ap.add_argument("--driver", type=Path, default=HERE.parents[1] / "go/build" /
                    ("libadbc_driver_redis.dylib" if sys.platform == "darwin"
                     else "libadbc_driver_redis.so"))
    ap.add_argument("--output", type=Path, default=HERE / "results.json")
    ap.add_argument("--resume-result", type=Path, help="Resume a interrupted load after prefix validation")
    ap.add_argument("--reuse-published-result", type=Path,
                    help="Skip ingestion: reuse the retained table of an untimed managed-streams result "
                         "that published every row; full load validation still runs before timing")
    ap.add_argument("--cleanup", action="store_true",
                    help="Drop only this run's generated table and schema on completion")
    ap.add_argument("--query-workers", type=int, default=None, choices=range(1, 33),
                    help="Override automatic driver workers for eligible individual aggregates")
    ap.add_argument("--query-timeout", type=float, default=1200)
    ap.add_argument("--skip-repeats-after-timeout", action="store_true",
                    help="Skip trials 2 and 3 of a query whose first trial reaches --query-timeout")
    ap.add_argument("--trial-memory-mib", type=int, default=None,
                    help="Hard per-trial RAM limit; defaults to half the available host/cgroup RAM")
    ap.add_argument("--deadline", type=float, default=float("inf"),
                    help="UTC epoch deadline for stopping within the deployment budget")
    ap.add_argument("--finops-config", type=Path,
                    help="Required for full AWS runs: live exemption and independent cleanup preflight")
    ap.add_argument("--aws-preflight-stdin", action="store_true",
                    help="Read short-lived SDK credentials for cluster preflight from stdin; never persist them")
    args = ap.parse_args()
    storage = storage_mode(args.rows, args.storage)
    try:
        loader_options("", storage, args.load_statement_timeout)  # validate before any work
    except ValueError as error:
        ap.error(str(error))
    if args.query_timeout <= 0 or not math.isfinite(args.query_timeout):
        ap.error("Query timeout must be finite and positive")
    try:
        trial_memory_mib = resolve_memory_limit(args.trial_memory_mib)
        check_isolation(trial_memory_mib)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        ap.error(str(error))
    if args.load_strategy == "managed-streams":
        if min(args.load_validation_memory_mib, args.load_validation_temp_mib,
               args.load_validation_timeout) <= 0 or not math.isfinite(args.load_validation_timeout):
            ap.error("Managed validation memory/disk/time limits must be finite and positive")
        try:
            import duckdb
        except ImportError:
            ap.error("managed-streams validation requires DuckDB")
        if not 1 <= args.load_workers <= 4:
            ap.error("managed-streams requires 1..4 writers")
        if args.load_prefetch or args.resume_result:
            ap.error("managed-streams has no producer queue and cannot resume uncertain streams")
    elif args.reuse_published_result:
        ap.error("--reuse-published-result applies only to managed-streams loads")
    prefetch = args.load_strategy == "batches" and (args.load_workers > 1 or args.load_prefetch)
    placement = validate_placement(json.loads(args.placement.read_text()))
    try:
        uri = deployment_uri(args.deployment, os.environ, placement["database"].get("primary_hosts", ()))
    except ValueError as error:
        ap.error(str(error))
    if args.deployment in ("self-hosted", "software") and not math.isfinite(args.deadline):
        ap.error("Self-hosted and software runs require a finite --deadline (UTC epoch)")
    software = None
    if args.deployment == "software":
        try:
            software = software_api.config_from_environment(os.environ)
            software_preflight = software_api.verify(software, storage)
        except (OSError, ValueError) as error:
            ap.error(f"Redis Software verification failed: {error}")
    if not 0 < args.rows <= FULL_ROWS or args.batch_size <= 0 or args.load_workers <= 0:
        ap.error("Invalid row limit or batch size")
    if args.output.exists():
        ap.error("Output already exists; choose a new path to preserve previous results")
    ddl = (args.upstream / "postgresql/create.sql").read_text()
    queries = (args.upstream / "postgresql/queries.sql").read_text().splitlines()
    if len(queries) != 43 or any(not q.endswith(";") for q in queries):
        ap.error("Expected the 43 official, single-line PostgreSQL queries")
    schema = arrow_schema(ddl)
    parquet = pq.ParquetFile(args.parquet, pre_buffer=False, memory_map=False)
    source_metadata = parquet.metadata
    if args.load_strategy == "managed-streams":
        parquet.close()
    if source_metadata.num_rows < args.rows:
        ap.error("Parquet file has fewer rows than requested")
    with args.driver.open("rb") as driver_file:
        driver_sha256 = hashlib.file_digest(driver_file, "sha256").hexdigest()
    source_sha256 = None
    if args.hash_source:
        with args.parquet.open("rb") as source_file:
            source_sha256 = hashlib.file_digest(source_file, "sha256").hexdigest()
    previous = json.loads(args.resume_result.read_text()) if args.resume_result else None
    if previous:
        if previous["metadata"].get("storage", "ram") != storage:
            raise ValueError("Resume storage differs; select the original --storage explicitly")
        if args.load_workers != 1 or previous["metadata"].get("load_workers", 1) != 1:
            ap.error("Parallel loads cannot resume: row IDs do not preserve source order")
        if previous["trials"] or previous["metadata"]["requested_rows"] != args.rows:
            raise ValueError("Resume requires an interrupted load at the same scale")
        if previous["metadata"].get("driver_binary_sha256", driver_sha256) != driver_sha256:
            raise ValueError("Resume driver binary differs")
        if previous["metadata"]["driver_commit"] != commit(HERE.parents[1]):
            raise ValueError("Resume driver commit differs")
    reused = json.loads(args.reuse_published_result.read_text()) if args.reuse_published_result else None
    namespace = previous["metadata"]["namespace"] if previous else "clickbench_" + uuid.uuid4().hex[:12]
    if not re.fullmatch(r"clickbench_[a-f0-9]{12}", namespace):
        raise ValueError("Invalid benchmark namespace")
    result = {
        "system": system_label(args.deployment, storage),
        "machine": args.machine,
        "date": datetime.date.today().isoformat(),
        "tags": ["managed" if args.deployment == "cloud" else "self-hosted", "no-cold"],
        "load_time": None, "data_size": None, "result": [[None] * 3 for _ in queries],
        "metadata": {"upstream_commit": commit(args.upstream),
                     "driver_commit": commit(HERE.parents[1]),
                     "driver_binary_sha256": driver_sha256,
                     "requested_rows": args.rows, "loaded_rows": 0,
                     "batch_size": args.batch_size, "load_workers": args.load_workers,
                     "load_strategy": args.load_strategy,
                     "source_reader_policy": "pre_buffer=False; one row-group reader per stream; no producer queue" if args.load_strategy == "managed-streams" else "pre_buffer=False; one file reader",
                     "client_os": platform.platform(),
                     "network_route": placement["runner"].get("network_route", "unverified; record route before performance attribution"),
                     "schema_sha256": hashlib.sha256(ddl.encode()).hexdigest(),
                     "arrow_schema_sha256": hashlib.sha256(schema.serialize().to_pybytes()).hexdigest(),
                     "source_sha256": source_sha256,
                     "source_fingerprint": {"kind": "file stat and row-group counts (not content hash)", "bytes": args.parquet.stat().st_size, "mtime_ns": args.parquet.stat().st_mtime_ns, "row_groups": [source_metadata.row_group(g).num_rows for g in range(source_metadata.num_row_groups)]},
                     "load_prefetch_batches": 2 * args.load_workers if prefetch else 0,
                     "resume_safe_source_order": args.load_workers == 1 and args.load_strategy == "batches",
                     "source_rows": source_metadata.num_rows,
                     "official_scale": args.rows == FULL_ROWS,
                     "namespace": namespace, "columns": 105,
                     "placement": placement,
                     "deployment": args.deployment,
                     "storage": storage,
                     "query_timeout_seconds": args.query_timeout,
                     "load_statement_timeout_seconds": args.load_statement_timeout,
                     "repeat_policy": ("trials 2 and 3 skipped after a first-trial query deadline"
                                       if args.skip_repeats_after_timeout else "three trials per query"),
                     "trial_memory_limit_mib": trial_memory_mib,
                     "trial_isolation": "systemd-cgroup-v2",
                     "query_workers": args.query_workers,
                     "connection_protocol": "RESP3 (driver and control client); fresh driver connection per trial",
                     "aggregate_pushdown": "exact", "timing": "execute + Arrow fetch",
                     "correctness": "row count checked; query fingerprints need reference validation",
                     "queries_sha256": hashlib.sha256("\n".join(queries).encode()).hexdigest()},
        "queries": queries, "trials": [],
    }
    if software:
        result["metadata"]["software_preflight"] = software_preflight
    reuse = None
    if reused:
        try:
            reuse = published_load(reused, result["metadata"])
        except (KeyError, ValueError) as error:
            ap.error(f"Cannot reuse the published load: {error}")
        namespace = result["metadata"]["namespace"] = reuse["namespace"]
        result["metadata"]["reused_load"] = {
            "source_result_sha256": hashlib.sha256(args.reuse_published_result.read_bytes()).hexdigest(),
            "source_result_date": reused.get("date"),
            "publication_ack_seconds": reuse["publication_seconds"],
            "source_complete_seconds": reuse["source_complete_seconds"],
            "stream_load": reused["metadata"]["stream_load"],
            "validation": "full native row-ID membership and typed source samples rerun in this session before timing"}
    if args.rows == FULL_ROWS and placement["runner"]["provider"].lower() == "aws":
        if not args.finops_config:
            ap.error("Full AWS runs require --finops-config; ownership tags do not prove protection")
        from finops import verify_live, utc
        config = json.loads(args.finops_config.read_text())
        if config["region"] != placement["runner"]["region"] or config["instance_id"] != placement["runner"].get("instance_id"):
            ap.error("FinOps protection region/instance differs from runner placement")
        if config.get("protection_mode") == "ec2-api-termination-protection":
            if args.deployment != "self-hosted":
                ap.error("Cluster API protection applies only to explicit self-hosted runs")
            from cluster_finops import verify_live as verify_cluster
            credentials = json.load(sys.stdin) if args.aws_preflight_stdin else None
            try:
                result["metadata"]["finops_protection"] = verify_cluster(config, credentials)
            finally:
                if credentials is not None:
                    credentials.clear()
        else:
            result["metadata"]["finops_protection"] = verify_live(config)
        args.deadline = min(args.deadline, utc(config["expires_at"]).timestamp())
        result["metadata"]["spending_deadline_utc"] = config["expires_at"]
    args.output.parent.mkdir(parents=True, exist_ok=True)
    # No connection URI or raw server errors are written to the output.
    client = redis.Redis.from_url(uri, socket_connect_timeout=10, socket_timeout=30, protocol=3)
    client.ping()
    if args.deployment == "self-hosted" and client.info("cluster").get("cluster_enabled"):
        client.close()
        client = redis.RedisCluster.from_url(uri, socket_connect_timeout=10, socket_timeout=30, protocol=3)
        if previous:
            ap.error("Cluster loads do not support --resume-result")
        result["metadata"]["cluster_primaries"] = len(client.get_primaries())
        result["metadata"]["cluster_replicas"] = len(client.get_replicas())
    client.execute_command("FT._LIST")
    info = client.info("server")
    result["metadata"]["redis_version"] = info.get("redis_version")
    result["metadata"]["modules"] = str(client.execute_command("MODULE", "LIST"))
    save(args.output, result)
    load_kwargs = loader_options(uri, storage, args.load_statement_timeout)
    with dbapi.connect(driver=str(args.driver.resolve()), autocommit=True,
                       db_kwargs=load_kwargs) as conn:
        with conn.cursor() as cur:
            # Unique schema; no existing tables, indexes, or Cloud settings are replaced.
            if not previous and not reuse:
                cur.execute(f"CREATE SCHEMA {namespace}")
            cur.execute(f"SET search_path TO {namespace}")
            try:
                started = time.perf_counter()
                if not previous and not reuse:
                    cur.execute(ddl)
                loaded = 0
                if previous:
                    # Exact __rowid bounds are safe here (<100M, far below 2^53).
                    reply = client.execute_command("FT.AGGREGATE", f"idx:{namespace}:hits", "*",
                        "GROUPBY", 0, "REDUCE", "COUNT", 0, "AS", "n",
                        "REDUCE", "MIN", 1, "@__rowid", "AS", "lo",
                        "REDUCE", "MAX", 1, "@__rowid", "AS", "hi", "DIALECT", 2)
                    if isinstance(reply, dict):
                        stats = reply["results"][0]["extra_attributes"] if "results" in reply else reply[b"results"][0][b"extra_attributes"]
                    else:
                        stats = dict(zip(reply[1][::2], reply[1][1::2]))
                    def stat(name):
                        return int(float(stats.get(name, stats.get(name.encode()))))
                    loaded = stat("n")
                    if not 0 < loaded <= args.rows or stat("lo") != 1 or stat("hi") != loaded:
                        raise ValueError("Retained rows are not a contiguous source prefix")
                    # Match full typed rows at the prefix start, middle and end.
                    for row_id in sorted({1, loaded // 2 or 1, loaded - 1 or 1, loaded}):
                        offset = row_id - 1
                        for group in range(parquet.num_row_groups):
                            size = parquet.metadata.row_group(group).num_rows
                            if offset < size:
                                sample = parquet.read_row_group(group).slice(offset, 1).to_batches()[0]
                                expected = pa.Table.from_batches([ingest_batch(convert_batch(sample, schema))]).to_pylist()
                                break
                            offset -= size
                        cur.execute(f"SELECT * FROM hits WHERE __rowid = {row_id}")
                        if cur.fetch_arrow_table().to_pylist() != expected:
                            raise ValueError(f"Retained source prefix sample differs at row {row_id}")
                    result["metadata"].update(resumed_from_rows=loaded, interrupted_load=True,
                        resume_validation="contiguous row IDs plus full typed source samples at start/middle/end")
                    save(args.output, result)
                    print(f"Verified retained prefix of {loaded:,} rows; resuming", flush=True)
                retained = loaded

                def batches():
                    for batch in source_batches(parquet, schema, args.batch_size,
                                                args.rows, retained):
                        if time.time() >= args.deadline:
                            result["metadata"]["stopped_for_budget"] = True
                            save(args.output, result)
                            raise RuntimeError("Budget deadline reached during ingestion")
                        yield batch

                @contextmanager
                def writer():
                    if not prefetch:
                        yield lambda batch: cur.adbc_ingest("hits", ingest_batch(batch), mode="append", db_schema_name=namespace)
                        return
                    with dbapi.connect(driver=str(args.driver.resolve()), autocommit=True,
                                       db_kwargs=load_kwargs) as worker_conn:
                        with worker_conn.cursor() as worker_cur:
                            def append(batch):
                                if time.time() >= args.deadline:
                                    raise RuntimeError("Budget deadline reached during ingestion")
                                worker_cur.adbc_ingest("hits", ingest_batch(batch), mode="append", db_schema_name=namespace)
                            yield append

                if reuse:
                    loaded = reuse["rows"]
                elif args.load_strategy == "managed-streams":
                    assignments = row_group_assignments(source_metadata, args.rows, args.load_workers)

                    @contextmanager
                    def stream_writer():
                        with dbapi.connect(driver=str(args.driver.resolve()), autocommit=True,
                                           db_kwargs=load_kwargs) as worker_conn:
                            with worker_conn.cursor() as worker_cur:
                                yield StreamWriter(
                                    lambda reader: worker_cur.adbc_ingest("hits", reader, mode="append", db_schema_name=namespace),
                                    worker_cur.adbc_cancel)

                    def stream_progress(snapshot):
                        result["metadata"]["stream_load"] = snapshot
                        result["metadata"]["preserve_owned_data"] = snapshot["preserve_owned_data"]
                        result["metadata"]["loaded_rows"] = snapshot["acknowledged_rows"]
                        save(args.output, result)

                    empty = pa.RecordBatch.from_arrays([pa.array([], type=f.type) for f in schema], schema=schema)
                    try:
                        measured = ingest_streams(args.parquet, source_metadata, assignments,
                            ingest_batch(empty).schema, args.batch_size,
                            lambda batch: ingest_batch(convert_batch(batch, schema)),
                            stream_writer, progress=stream_progress, deadline=args.deadline)
                    except BaseException as error:
                        snapshot = getattr(error, "stream_snapshot", None)
                        if snapshot is not None:
                            stream_progress(snapshot)
                        raise
                    loaded = measured["acknowledged_rows"]
                else:
                    last_checkpoint = loaded // 1_000_000
                    with closing(ingest_batches(batches(), writer, args.load_workers, prefetch=prefetch)) as counts:
                        for count in counts:
                            loaded += count
                            if loaded // 1_000_000 > last_checkpoint or loaded == args.rows:
                                last_checkpoint = loaded // 1_000_000
                                result["metadata"]["loaded_rows"] = loaded
                                save(args.output, result)
                                print(f"Ingested {loaded:,}/{args.rows:,} rows", flush=True)
                            if time.time() >= args.deadline:
                                result["metadata"]["stopped_for_budget"] = True
                                save(args.output, result)
                                raise RuntimeError("Budget deadline reached during ingestion")
                # Cloud indexing can lag the completed writes. Include readiness
                # in load time rather than benchmarking incomplete indexes.
                if args.load_strategy != "managed-streams":
                    deadline = time.monotonic() + 600
                    while True:
                        num_docs, indexing = index_status(client, f"idx:{namespace}:hits")
                        if num_docs and all(count == loaded for count in num_docs) and indexing == 0:
                            break
                        if time.monotonic() > deadline:
                            raise RuntimeError("ClickBench index not ready after 600 seconds")
                        time.sleep(1)
                if args.load_strategy == "managed-streams":
                    result["metadata"]["stream_validation"] = validate_managed_stream(
                        cur, args.parquet, source_metadata, schema, loaded,
                        memory_mib=args.load_validation_memory_mib,
                        max_temp_mib=args.load_validation_temp_mib,
                        timeout=args.load_validation_timeout, deadline=args.deadline,
                        temp_parent=args.load_validation_temp_directory)
                else:
                    cur.execute("SELECT COUNT(*) FROM hits")
                    actual = cur.fetchone()[0]
                    if actual != loaded:
                        raise RuntimeError(f"Ingest count mismatch: expected {loaded}, got {actual}")
                elapsed_load = time.perf_counter() - started
                result["load_time"] = None if previous or reuse else elapsed_load
                if previous:
                    result["metadata"]["resumed_remaining_load_seconds"] = elapsed_load
                if reuse:
                    result["metadata"]["reused_load"]["validation_seconds"] = elapsed_load
                result["metadata"]["loaded_rows"] = loaded
                save(args.output, result)
                print(f"Loaded {loaded:,} rows in {elapsed_load:.2f}s in this session; schema {namespace}", flush=True)
                if software:
                    # Re-verify after loading: timing starts only on the verified target.
                    result["metadata"]["software_prequery"] = software_api.verify(software, storage)
                    save(args.output, result)
                for number, sql in enumerate(queries, 1):
                    for trial in range(3):
                        record = {"query": number, "trial": trial + 1}
                        if trial and skip_repeats(args.skip_repeats_after_timeout, result["trials"][-trial]):
                            record.update(seconds=None, skipped="first trial reached the query deadline")
                            result["trials"].append(record)
                            save(args.output, result)
                            continue
                        raw = args.output.parent / (args.output.stem + "-raw")
                        raw.mkdir(exist_ok=True)
                        job_path = raw / f"q{number:02}-{trial + 1}-job.json"
                        output_path = raw / f"q{number:02}-{trial + 1}.json"
                        remaining = args.deadline - time.time()
                        if remaining <= 0:
                            record.update(seconds=None, error_type="BudgetDeadline")
                            result["trials"].append(record)
                            result["metadata"]["stopped_for_budget"] = True
                            save(args.output, result)
                            continue
                        job_path.write_text(json.dumps({"driver": str(args.driver.resolve()),
                            "namespace": namespace, "sql": sql, "storage": storage,
                            "query_workers": args.query_workers, "output": str(output_path.resolve())}))
                        output_path.unlink(missing_ok=True)
                        progress_path(output_path).unlink(missing_ok=True)
                        execution_path(output_path).unlink(missing_ok=True)
                        try:
                            record.update(run_isolated(
                                [sys.executable, str(HERE / "trial.py"), str(job_path), "--credentials-stdin"],
                                timeout=min(args.query_timeout, remaining), memory_mib=trial_memory_mib,
                                credentials={"uri": uri}))
                            if not record.get("error_type") and not output_path.exists():
                                record.update(seconds=None, error_type="WorkerExit")
                            elif not record.get("error_type"):
                                measured = json.loads(output_path.read_text())
                                record.update({k:v for k,v in measured.items() if k != "values"})
                                result["result"][number - 1][trial] = measured["seconds"]
                        except Exception as error:
                            # Exception type/status aid diagnosis without leaking credentials.
                            record.update(seconds=None, error_type=type(error).__name__,
                                          status=str(getattr(error, "status_code", "unknown")))
                        annotate_failure(record, output_path)
                        result["trials"].append(record)
                        save(args.output, result)
                    print(f"Q{number:02}: {result['result'][number - 1]}", flush=True)
                if software:
                    result["metadata"]["software_postflight"] = software_api.verify(software, storage)
                    save(args.output, result)
            finally:
                if cleanup_allowed(args.cleanup, result["metadata"]):
                    cur.execute("DROP TABLE IF EXISTS hits")
                    cur.execute("SET search_path TO public")
                    cur.execute(f"DROP SCHEMA {namespace}")
                    result["metadata"]["cleaned_up"] = True
                    save(args.output, result)
                elif args.cleanup:
                    result["metadata"]["cleanup_skipped"] = "statement publication/cancellation outcome unknown; owned data preserved"
                    save(args.output, result)
    client.close()
    parquet.close()


if __name__ == "__main__":
    main()
