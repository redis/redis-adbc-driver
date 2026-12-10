#!/usr/bin/env python3
"""Summarize TestSnapshotPointStageProfile observations by driver stage.

Reads the retained final-version profiles next to this script (or the files
given as arguments) and writes one CSV row per route, run, case and stage.
Offline only: it never starts Redis. Shares are of the per-case median total.
"""
import csv
import gzip
import json
from pathlib import Path
import statistics
import sys

HERE = Path(__file__).parent
FINAL = [
    ("macos_published_port", 1, HERE / "macos-published-port.json.gz"),
    ("linux_netns", 1, HERE / "linux-netns-1.json.gz"),
    ("linux_netns", 2, HERE / "linux-netns-2.json.gz"),
    ("linux_netns", 3, HERE / "linux-netns-3.json.gz"),
]
STAGES = [
    "pin_acquire",
    "metadata_chain",
    "segment_index_proof",
    "row_read",
    "row_read_with_leases",
    "lease_validate",
    "pin_release",
    "other",
]


def stage(call):
    frames, shape = call["frames"], call["shape"]
    if any("resolveSnapshotMetadataRead" in f for f in frames):
        return "metadata_chain"
    if shape == "control_acquire" or any("validateSnapshotMetadataAndPin" in f for f in frames):
        return "pin_acquire"
    if any("validateSnapshotSegments" in f or "validateSnapshotTable" in f for f in frames):
        return "segment_index_proof"
    if shape == "control_release":
        return "pin_release"
    # docs/sdlc/changes/direct-read-lease-pipeline: both direct-read lease
    # checks in the newest segment's row-read pipeline.
    if {"control_valid", "hmget"} <= set(shape.split(",")):
        return "row_read_with_leases"
    if shape == "control_valid":
        return "lease_validate"
    if any("fetchSnapshotVisible" in f for f in frames):
        return "row_read"
    return "other"


def union_ms(calls):
    total, start, end = 0.0, None, None
    for a, b in sorted((c["start_ms"], c["start_ms"] + c["ms"]) for c in calls):
        if end is None or a > end:
            if end is not None:
                total += end - start
            start, end = a, b
        else:
            end = max(end, b)
    return total + (end - start if end is not None else 0.0)


def rows_for(route, run, path):
    profile = json.loads(gzip.decompress(path.read_bytes()))
    assert "hook_overhead_ms" in profile["samples"][0], "earlier diagnostic version"
    cases = list(dict.fromkeys(s["case"] for s in profile["samples"]))
    for case in cases:
        samples = [s for s in profile["samples"] if s["case"] == case]
        assert len(samples) == profile["samples_per_case"] and all(s["pool_reused"] for s in samples)
        attributed = [s for s in samples if s["attributed"]]
        plain = [s for s in samples if not s["attributed"]]
        totals = [s["ms"] - s["hook_overhead_ms"] for s in attributed]
        total = statistics.median(totals)
        base = [route, run, case, len(attributed)]
        per_stage = {k: ([], []) for k in STAGES}
        unions, cpu = [], []
        for s, t in zip(attributed, totals):
            sums, counts = dict.fromkeys(STAGES, 0.0), dict.fromkeys(STAGES, 0)
            for c in s["calls"]:
                k = stage(c)
                sums[k] += c["ms"]
                counts[k] += 1
            for k in STAGES:
                per_stage[k][0].append(counts[k])
                per_stage[k][1].append(sums[k])
            u = union_ms(s["calls"])
            assert abs(sum(c["ms"] for c in s["calls"]) - u) < 1e-6, "overlapping round trips"
            unions.append(u)
            cpu.append(t - u)
        for k in STAGES:
            counts, ms = per_stage[k]
            if max(counts) == 0:
                continue
            m = statistics.median(ms)
            yield base + [k, f"{statistics.median(counts):g}", f"{m:.3f}", f"{100 * m / total:.1f}"]
        rts = [sum(x) for x in zip(*(per_stage[k][0] for k in STAGES))]
        m = statistics.median(unions)
        yield base + ["redis_round_trips", f"{statistics.median(rts):g}", f"{m:.3f}", f"{100 * m / total:.1f}"]
        m = statistics.median(cpu)
        yield base + ["driver_cpu_and_gaps", "", f"{m:.3f}", f"{100 * m / total:.1f}"]
        yield base + ["total_minus_hook", "", f"{total:.3f}", "100.0"]
        m = statistics.median(s["ms"] for s in plain)
        yield [route, run, case, len(plain), "plain_total", "", f"{m:.3f}", ""]
        m = statistics.median(s["hook_overhead_ms"] for s in attributed)
        yield base + ["hook_overhead", "", f"{m:.3f}", ""]
        m = statistics.median(s["control_ms"] for s in samples)
        yield [route, run, case, len(samples), "control_hgetall", 1, f"{m:.3f}", ""]


def main():
    inputs = FINAL
    if len(sys.argv) > 1:
        inputs = [("argument", i + 1, Path(p)) for i, p in enumerate(sys.argv[1:])]
    writer = csv.writer(sys.stdout, lineterminator="\n")
    writer.writerow(["route", "run", "case", "samples", "stage", "round_trips_p50", "ms_p50", "share_of_total_p50_pct"])
    for route, run, path in inputs:
        writer.writerows(rows_for(route, run, path))


if __name__ == "__main__":
    main()
