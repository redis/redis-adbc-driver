#!/usr/bin/env python3
# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.
"""Summarizes fbm_measure.py scan runs: fbm_summary.py results.jsonl [results.jsonl...]

One Markdown row per (table, query, workers, mode): medians over runs, and a
check that every run of a shape returned the same digest in both modes.
"""
import json
import statistics
import sys
from collections import defaultdict


def med(xs):
    xs = [x for x in xs if x is not None]
    return statistics.median(xs) if xs else None


def main():
    runs = []
    for path in sys.argv[1:]:
        with open(path) as f:
            runs += [json.loads(line) for line in f if line.strip()]
    groups = defaultdict(list)
    digests = defaultdict(set)
    for r in runs:
        res = r.get("result") or {}
        if res.get("action") != "scan":
            continue
        key = (res["table"], res["query"], int(res["workers"]), res["mode"])
        groups[key].append(r)
        digests[key[:3]].add(res["digest"])
        if r["exit"] != 0:
            print(f"FAILED {r['label']} exit {r['exit']}", file=sys.stderr)
    print("| Table | Query | Workers | Mode | Runs | Median s (all) | Rows/s | Shard CPU s | Main s | IO threads s | "
          "Flash fetches | RAM fetches | Dirty evictions | FCALL_RO | HMGET | Probe p99 ms | Probe max ms | Compressor GiB | Host compress MiB/s |")
    print("|" + "---|" * 19)
    for key in sorted(groups):
        rs = groups[key]
        res = [r["result"] for r in rs]
        secs = [x["seconds"] for x in res]
        d = [r["shard_delta"] for r in rs]
        # Aggregates: rows the driver processed (summed over repeats). A
        # streamed SELECT * writes its diagnostics when ExecuteQuery returns,
        # so use the rows fetched instead.
        repeat = (res[0].get("extra") or {}).get("repeat", 1)
        rows = res[0]["rows"] * repeat if key[1] == "wide" else res[0]["diagnostics"].get("processed_rows") or res[0]["rows"]
        def f(v, p=1):
            return "–" if v is None else f"{v:,.{p}f}"
        print("| " + " | ".join([
            key[0], key[1], str(key[2]), key[3], str(len(rs)),
            f"{f(med(secs), 2)} ({', '.join(f'{s:.2f}' for s in secs)})",
            f(rows / med(secs), 0),
            f(med([x.get("used_cpu_user", 0) + x.get("used_cpu_sys", 0) for x in d])),
            f(med([x.get("used_cpu_user_main_thread", 0) + x.get("used_cpu_sys_main_thread", 0) for x in d])),
            f(med([r.get("thread_cpu_s", {}).get("bigstore", 0) for r in rs])),
            f(med([x.get("ram_fetch_hit_ratio_flash", 0) for x in d]), 0),
            f(med([x.get("ram_fetch_hit_ratio_ram", 0) for x in d]), 0),
            f(med([x.get("ram_dirty_evictions", 0) for x in d]), 0),
            f(med([x["diagnostics"].get("redis_fcall_ro_commands") for x in res]), 0),
            f(med([x["diagnostics"].get("redis_hmget_commands") for x in res]), 0),
            f(med([x["probe"].get("p99_ms") for x in res]), 2),
            f(max(x["probe"].get("max_ms", 0) for x in res), 1),
            f(med([r["host"]["compressor_gib_start"] for r in rs])),
            f(max(r["host"]["compress_mib_s"] for r in rs), 0),
        ]) + " |")
    for shape, ds in sorted(digests.items()):
        if len(ds) != 1:
            print(f"\nDIGEST MISMATCH {shape}: {ds}")


if __name__ == "__main__":
    main()
