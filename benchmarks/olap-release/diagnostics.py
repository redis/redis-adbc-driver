"""Public per-query diagnostics: a whitelisted driver sidecar and the Flex object split.

The driver's adbc.redis.execution_diagnostics_file sidecar (docs/execution-diagnostics.md)
carries plans with SQL literals, column names and index queries. Only the fields
listed here reach a public record: numbers, booleans, driver identifiers, and
counts or presence flags in place of literal-bearing values.

flex_tiers() samples INFO over RESP3 for the RAM/flash object split. On Redis
Software 8.8 Flex the database endpoint does not report it (2026-11-26): its
proxy answers no Bigredis section and keeps only keys/expires/avg_ttl on db0.
The sample then says so, and never estimates a split. A private profile may
name a caller-owned command (flex_tier_sampler) that prints the split; its
output is whitelisted like the sidecar. The bundled flex_tier_sampler.py reads
the management API; this module and run.py never do.

The DuckDB-over-ADBC route can opt into the same driver files with the profile's
duckdb_adbc_execution_diagnostics (#770). ATTACH options last for the whole
attachment, so they then cover the warm-up and the timed runs. Each run is
recorded by counts and sums only (summarize_run), never by plan.

A private profile can also turn on the driver's stage history and heap profiles
(#760) for the instrumented runs: execution_aids(). Stages are sanitized like the
plan; heap profiles stay in the profile's private directory and only their count
is recorded.

This module imports neither engine; redis-py is imported only when sampling.
"""

import datetime
import json
import math
import os
from pathlib import Path
import re
import subprocess
import time


OPTION = "adbc.redis.execution_diagnostics_file"
STAGES_OPTION = "adbc.redis.execution_diagnostics_stages"
HEAP_OPTION = "adbc.redis.execution_heap_profile_dir"
# Private profile keys for those driver options (#760); absent means off.
STAGES_PROFILE_OPTION = "redis_execution_diagnostics_stages"
HEAP_PROFILE_OPTION = "redis_execution_heap_profile_dir"
MAX_STAGES = 1000
WARMUP_SIDECAR = "{engine}-warmup-diagnostics.json"
# Off by default: an ATTACH option applies to every run, so it would sample the
# timed runs, which stay uninstrumented on the direct route.
DUCKDB_ADBC_UNAVAILABLE = ("not recorded: an ATTACH (database) option applies to every run, so recording would "
                           "sample the timed runs; set duckdb_adbc_execution_diagnostics in the profile to opt in")
DUCKDB_ADBC_PROFILE_OPTION = "duckdb_adbc_execution_diagnostics"
# Inside the private per-query folder: one subfolder per run (run-<repeat>).
DUCKDB_ADBC_DIRECTORY = "duckdb_adbc-diagnostics"

IDENTIFIER = re.compile(r"[a-z][a-z0-9_]{0,63}")
# A partition read's file ends stream_closed or stream_failed (driver #767).
STATUSES = frozenset({"running", "execute_returned", "execute_failed", "stream_closed", "stream_failed"})
STREAM_STATUSES = frozenset({"stream_closed", "stream_failed"})
# Summed over a run's execution files: counts and seconds only.
RUN_SUMS = ("processed_rows", "matched_rows", "redis_commands", "redis_pipeline_executions", "redis_hmget_commands", "redis_fcall_ro_commands", "redis_round_trip_worker_seconds",
            "socket_read_worker_seconds", "connection_read_bytes", "connection_written_bytes")
METRICS = ("version", "execute_elapsed_seconds", "worker_grant", "processed_rows", "matched_rows",
           "redis_commands", "redis_pipeline_executions", "redis_hmget_commands", "redis_fcall_ro_commands", "redis_round_trip_worker_seconds", "socket_read_worker_seconds",
           "connection_read_bytes", "connection_written_bytes", "process_allocated_bytes_during_execute",
           "process_heap_bytes", "flex_window_counts", "flex_window_refusals")
# Driver-chosen booleans, sizes, counts and input positions; never SQL values.
PLAN_VALUES = frozenset({
    "hash_scan", "index_sort", "search_result_cap", "aggregate_result_cap", "late_projection", "tie_sort",
    "workers", "dimension_count", "output_page_rows", "exact_directory_ranges", "chunk_count",
    "chunk_row_target", "source_cache_per_worker", "snowflake", "parallel_dimensions",
    "complete_flex_candidates", "fact", "dimension_rows", "dimension_cap", "spilled_dimension",
    "spill_partitions", "order", "checked_integer_inputs", "partition_rows", "server_source_tuples",
    "client_compact_tuples", "compact_probe_max_seconds", "partial_groups", "count_groups",
    "encoded_group_key_mask", "live_unmanaged", "input_slots", "bound_residual", "cohort_members",
    "physical_fields", "visible_index_queries", "candidate_chunks", "candidate_window_counts",
    "candidate_windows_over_budget", "fact_prefetch_after_dimensions", "prefetched_candidates",
    "transient_rows"})
PLAN_IDENTIFIERS = ("kind", "reason", "source")
# Literal-bearing lists are recorded only by their length.
PLAN_COUNTS = {"columns": "column_count", "sort": "sort_key_count", "input_columns": "input_column_count",
               "group_expressions": "group_expression_count"}
# The join-order plan's per-input entries are already positions, row counts and flags.
JOIN_INPUT_FIELDS = frozenset({"input", "source_rows", "candidate_rows", "in_memory", "snapshot_overlay",
                               "index_filter", "residual_filter", "local_filter_count",
                               "compiled_scalar_filter", "large_published_native"})
JOIN_SCOPE_FIELDS = frozenset({"snapshot", "pin", "shared_pin", "store_match", "maintenance", "operation",
                               "write", "retained", "partition_executor"})
AGGREGATE_METRICS = ("workers", "partition_attempts", "group_limit_retries", "row_fallbacks", "returned_tuples",
                     "represented_rows", "logical_value_bytes", "redis_reply_seconds",
                     "partition_worker_seconds", "merge_wall_seconds", "spill_written_bytes",
                     "row_scan_partitions", "spill_read_bytes", "spill_read_worker_seconds",
                     "spill_write_worker_seconds", "spill_sort_worker_seconds",
                     "partition_fetch_worker_seconds", "merge_elapsed_seconds", "compact_tuple_worker_seconds")
MAX_LIST = 256
# A stage's own fields besides its plan: counts, seconds and the driver's flag.
STAGE_METRICS = ("stage", "elapsed_seconds", "processed_rows", "matched_rows", "redis_commands",
                 "connection_read_bytes")
SAMPLER_OPTION = "flex_tier_sampler"
SAMPLER_TIMEOUT_SECONDS = 30
SAMPLER_MAX_OUTPUT = 64 << 10
SAMPLER_COUNTS = ("ram_objects", "flash_objects", "ram_clean_objects", "ram_dirty_objects", "keys",
                  "used_memory_bytes", "used_flash_bytes")
SAMPLER_TIMES = ("interval_start_utc", "interval_end_utc")


def _number(value):
    return type(value) in (int, float) and math.isfinite(value)


def _scalar(value):
    return type(value) is bool or _number(value)


def _identifier(value):
    return isinstance(value, str) and IDENTIFIER.fullmatch(value) is not None


def _values(value):
    """A plan value: a boolean or finite number, or a short list of them."""
    if _scalar(value):
        return True
    return isinstance(value, list) and len(value) <= MAX_LIST and all(_scalar(v) for v in value)


def _fields(value, allowed):
    return {k: v for k, v in value.items() if k in allowed and _scalar(v)} if isinstance(value, dict) else None


def sanitize_plan(plan):
    clean = {k: plan[k] for k in PLAN_IDENTIFIERS if _identifier(plan.get(k))}
    clean.update({k: v for k, v in plan.items() if k in PLAN_VALUES and _values(v)})
    if "search_query" in plan:
        clean["index_filter"] = isinstance(plan["search_query"], str) and plan["search_query"] not in ("", "*")
    if "residual" in plan:
        clean["residual"] = plan["residual"] not in (None, False)
    if "pushed_limit" in plan:
        clean["limit_pushed"] = plan["pushed_limit"] is not None
    for key, name in PLAN_COUNTS.items():
        if isinstance(plan.get(key), list):
            clean[name] = len(plan[key])
    if isinstance(plan.get("inputs"), list) and len(plan["inputs"]) <= MAX_LIST:
        inputs = [_fields(item, JOIN_INPUT_FIELDS) for item in plan["inputs"]]
        if all(item is not None for item in inputs):
            clean["inputs"] = inputs
    scope = _fields(plan.get("scope"), JOIN_SCOPE_FIELDS)
    if scope is not None:
        clean["scope"] = scope
    return clean


def sanitize_stage(stage):
    """One entry of the driver's stage history (#760), reduced like a plan."""
    clean = {k: stage[k] for k in STAGE_METRICS if _number(stage.get(k))}
    if type(stage.get("current")) is bool:
        clean["current"] = stage["current"]
    if _identifier(stage.get("phase")):
        clean["phase"] = stage["phase"]
    if isinstance(stage.get("plan"), dict):
        clean["plan"] = sanitize_plan(stage["plan"])
    return clean


def execution_aids(private, suite, query, engine):
    """The profile's opt-in driver aids (#760) as driver options for one query and engine; {} when off.

    The stage count is an integer from 1 to MAX_STAGES. The heap profile
    directory is an absolute private path; each query and engine gets its own
    subdirectory, outside the per-query folder so the profiles outlive it."""
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    options = {}
    stages = config.get(STAGES_PROFILE_OPTION)
    if stages is not None:
        if type(stages) is not int or not 1 <= stages <= MAX_STAGES:
            raise ValueError(f"{STAGES_PROFILE_OPTION} must be an integer from 1 to {MAX_STAGES}")
        options[STAGES_OPTION] = str(stages)
    heap = config.get(HEAP_PROFILE_OPTION)
    if heap is not None:
        if not isinstance(heap, str) or not Path(heap).is_absolute():
            raise ValueError(f"{HEAP_PROFILE_OPTION} must be an absolute directory path")
        options[HEAP_OPTION] = str(Path(heap) / suite / str(query) / engine)
    return options


def aids_record(options):
    """What the record says about the aids in use: the stage count and whether heap profiles are on."""
    return {"stages": int(options[STAGES_OPTION]) if STAGES_OPTION in options else 0,
            "heap_profiles": HEAP_OPTION in options}


def heap_profile_count(options):
    """The heap profiles in the aid's directory, never their names or the path."""
    directory = options.get(HEAP_OPTION)
    return len(list(Path(directory).glob("*.pb.gz"))) if directory and Path(directory).is_dir() else 0


def sanitize(snapshot):
    """The public copy of one driver diagnostics snapshot (see module docstring)."""
    clean = {}
    if snapshot.get("status") in STATUSES:
        clean["status"] = snapshot["status"]
    if _identifier(snapshot.get("phase")):
        clean["phase"] = snapshot["phase"]
    clean.update({k: snapshot[k] for k in METRICS if _number(snapshot.get(k))})
    if isinstance(snapshot.get("plan"), dict):
        clean["plan"] = sanitize_plan(snapshot["plan"])
    stages = snapshot.get("stages")
    if isinstance(stages, list):
        clean["stages"] = [sanitize_stage(s) for s in stages[:MAX_LIST] if isinstance(s, dict)]
    if _number(snapshot.get("stages_dropped")):
        clean["stages_dropped"] = snapshot["stages_dropped"]
    if "heap_profiles" in snapshot:
        clean["heap_profiles"] = isinstance(snapshot["heap_profiles"], str)
    metrics = snapshot.get("aggregate_metrics")
    if isinstance(metrics, dict):
        aggregate = {k: metrics[k] for k in AGGREGATE_METRICS if _number(metrics.get(k))}
        if _identifier(metrics.get("strategy")):
            aggregate["strategy"] = metrics["strategy"]
        if aggregate:
            clean["aggregate_metrics"] = aggregate
    return clean


def summarize_run(paths):
    """One run's driver execution files, by counts and sums only (#770).

    Statuses outside the driver's known set count as "other", undecodable files
    as "unreadable". Partition reads are the stream_* files. No plan, phase,
    name or value reaches the summary."""
    summary = {"files": 0, "statuses": {}, "partition_reads": 0, **{key: 0 for key in RUN_SUMS},
               "max_execute_elapsed_seconds": 0}
    stages = dropped = None
    for path in paths:
        summary["files"] += 1
        try:
            snapshot = json.loads(Path(path).read_text())
        except (OSError, ValueError):
            snapshot = None
        if not isinstance(snapshot, dict):
            summary["statuses"]["unreadable"] = summary["statuses"].get("unreadable", 0) + 1
            continue
        status = snapshot.get("status") if snapshot.get("status") in STATUSES else "other"
        summary["statuses"][status] = summary["statuses"].get(status, 0) + 1
        if status in STREAM_STATUSES:
            summary["partition_reads"] += 1
        for key in RUN_SUMS:
            if _number(snapshot.get(key)):
                summary[key] += snapshot[key]
        if _number(snapshot.get("execute_elapsed_seconds")):
            summary["max_execute_elapsed_seconds"] = max(summary["max_execute_elapsed_seconds"],
                                                         snapshot["execute_elapsed_seconds"])
        # With the stage history on (#760), the stages each file kept and dropped.
        if isinstance(snapshot.get("stages"), list):
            stages = (stages or 0) + len(snapshot["stages"])
        if _number(snapshot.get("stages_dropped")):
            dropped = (dropped or 0) + snapshot["stages_dropped"]
    if stages is not None:
        summary["stages"] = stages
    if dropped is not None:
        summary["stages_dropped"] = dropped
    return summary


def collect_run(directory, repeat):
    """Move the files one run left in the ATTACH directory into run-<repeat>/, and summarize them.

    The files stay private: the per-query folder is removed after the query,
    and a failed validation moves them to failed-artifacts/."""
    directory = Path(directory)
    target = directory / f"run-{repeat}"
    target.mkdir(mode=0o700, parents=True, exist_ok=True)
    moved = []
    for path in sorted(directory.glob("*.execution.json")):
        destination = target / path.name
        os.replace(path, destination)
        moved.append(destination)
    return summarize_run(moved)


def utc_now():
    return datetime.datetime.now(datetime.timezone.utc)


def _count(value):
    return value if type(value) is int else None


def tiers(client):
    """Keys, endpoint used_memory and, when reported, the RAM/flash object split.

    The shard reports the split as ram= and disk= on bigdb0 in its
    Bigredis-Keyspace section. The proxy answers one section per INFO call."""
    keyspace = client.info("keyspace") or {}
    big = (client.info("Bigredis-Keyspace") or {}).get("bigdb0") or {}
    memory = client.info("memory") or {}
    db0 = keyspace.get("db0") or {}
    ram, flash = _count(big.get("ram")), _count(big.get("disk"))
    # INFO omits db0 when the database has no keys.
    return {"keys": _count(db0.get("keys")) if db0 else 0,
            "endpoint_used_memory": _count(memory.get("used_memory")),
            "ram_objects": ram, "flash_objects": flash,
            "split_available": ram is not None and flash is not None}


def tier_sampler(private):
    """The profile's flex_tier_sampler command (argv, no shell), or None."""
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    command = config.get(SAMPLER_OPTION)
    if command is None:
        return None
    if not (isinstance(command, list) and command and all(isinstance(a, str) and a for a in command)):
        raise ValueError(f"{SAMPLER_OPTION} must be a non-empty list of non-empty strings (a command run without a shell)")
    return command


def _sample_count(value):
    if type(value) is int:
        return value if value >= 0 else None
    if type(value) is float and math.isfinite(value) and value >= 0 and value == int(value):
        return int(value)
    return None


def _sample_time(value):
    if not isinstance(value, str):
        return None
    try:
        moment = datetime.datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None
    return moment.astimezone(datetime.timezone.utc).isoformat() if moment.tzinfo else None


def sanitize_sample(value):
    clean = {k: _sample_count(value.get(k)) for k in SAMPLER_COUNTS}
    clean.update({k: _sample_time(value.get(k)) for k in SAMPLER_TIMES})
    if _identifier(value.get("source")):
        clean["source"] = value["source"]
    return {k: v for k, v in clean.items() if v is not None}


def run_sampler(command):
    """Run the caller's sampler; keep only whitelisted output, never its text on failure."""
    started = time.monotonic()
    result = {}
    try:
        done = subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                              timeout=SAMPLER_TIMEOUT_SECONDS)
    except subprocess.TimeoutExpired:
        result["error"] = f"timed out after {SAMPLER_TIMEOUT_SECONDS} s"
    except Exception as exc:  # cannot start: missing executable, permissions
        result["error"] = type(exc).__name__
    else:
        value = None
        if done.returncode:
            result["error"] = f"exited with code {done.returncode}"
        elif len(done.stdout) > SAMPLER_MAX_OUTPUT:
            result["error"] = "output is larger than 64 KiB"
        else:
            try:
                value = json.loads(done.stdout)
            except ValueError:
                pass
            if isinstance(value, dict):
                result.update(sanitize_sample(value))
            else:
                result["error"] = "output is not one JSON object"
    result["seconds"] = round(time.monotonic() - started, 3)
    return result


def flex_tiers(private):
    """Sample tiers() over RESP3, then the optional sampler; failures are recorded, never raised."""
    import flex_compaction

    state = {"captured_utc": utc_now().isoformat()}
    client = None
    try:
        config = json.loads((Path(private) / "connection.json").read_text())
        client = flex_compaction.redis_client(config)
        state.update(tiers(client))
    except Exception as exc:  # the type only: messages can carry the URI
        state = {"captured_utc": state["captured_utc"], "error": type(exc).__name__}
    finally:
        if client is not None:
            try:
                client.close()
            except Exception:
                pass
    if state.get("split_available"):
        state["split_source"] = "endpoint_info"
    try:
        command = tier_sampler(private)
    except Exception as exc:  # run_query validates the option before any engine
        state["sampler"] = {"error": type(exc).__name__}
        command = None
    if command:
        sample = state["sampler"] = run_sampler(command)
        if not state.get("split_available"):
            state["split_available"] = all(k in sample for k in ("ram_objects", "flash_objects"))
            if state["split_available"]:
                state.update(ram_objects=sample["ram_objects"], flash_objects=sample["flash_objects"],
                             split_source="external_sampler")
    return state
