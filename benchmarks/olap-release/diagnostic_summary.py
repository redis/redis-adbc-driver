#!/usr/bin/env python3
"""Summarize saved warm-up diagnostics; never treat counters as timed-run profiles."""
import argparse
import collections
import json
from pathlib import Path


def summarize(root):
    result = {"diagnostic_scope": "instrumented warm-up ExecuteQuery only; not timed-run CPU attribution", "suites": {}}
    for suite in ("ssb", "tpch", "tpcds"):
        rows = [json.loads(line) for line in (root / suite / "queries.jsonl").read_text().splitlines() if line.strip()]
        diagnostics = [row["redis_warmup_execution_diagnostics"] for row in rows]
        totals = {engine: sum(row[f"{engine}_median_seconds"] for row in rows)
                  for engine in ("redis", "duckdb", "postgresql", "clickhouse")}
        counters = {key: sum(d[key] for d in diagnostics) for key in (
            "redis_commands", "connection_read_bytes", "connection_written_bytes",
            "process_allocated_bytes_during_execute")}
        slowest = sorted(rows, key=lambda row: row["redis_median_seconds"], reverse=True)[:5]
        result["suites"][suite] = {
            "queries": len(rows), "sum_query_medians_seconds": totals,
            "redis_over_baseline": {engine: totals["redis"] / totals[engine] for engine in totals if engine != "redis"},
            "warmup_counters": counters,
            "warmup_worker_grants": dict(collections.Counter(str(d["worker_grant"]) for d in diagnostics)),
            "top_five_share_of_redis_time": sum(row["redis_median_seconds"] for row in slowest) / totals["redis"],
            "slowest_queries": [{"query": row["query"], "result_rows": row["rows"],
                                 "redis_median_seconds": row["redis_median_seconds"],
                                 "warmup_diagnostics": row["redis_warmup_execution_diagnostics"]} for row in slowest],
        }
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=Path)
    args = parser.parse_args()
    print(json.dumps(summarize(args.results), indent=2) + "\n", end="")
