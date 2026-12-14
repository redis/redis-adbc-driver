#!/usr/bin/env python3
"""Compare baseline and candidate TestSnapshotPointStageProfile runs.

`compare.py runs` writes one CSV row per route, set, variant, run and case;
`compare.py comparison` writes baseline against candidate per route, set and
case, plus all Linux runs together ("all"); `compare.py stages` writes each
driver stage's median from all Linux attributed samples; `compare.py interval`
writes a run-level bootstrap interval for the Linux pooled median and p95.
Offline only. Stage rules come from ../point-stage-attribution/summarize.py.
Latencies are of the unhooked (plain) samples; round trips and stage counts
come from the attributed samples of the same run.
"""
import csv
import gzip
import importlib.util
import json
import math
from pathlib import Path
import statistics
import sys

HERE = Path(__file__).parent
_spec = importlib.util.spec_from_file_location("stages", HERE.parent / "point-stage-attribution" / "summarize.py")
stages = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(stages)

# (route, set, variant, run, file) in execution order. Planned: Linux
# A B B A A B, then macOS A B. Extension, declared after the planned runs and
# before looking at its data: five more A B B A blocks on the Linux route.
RUNS = [
    ("linux_netns", "planned", "baseline", 1, "linux-netns-baseline-1.json.gz"),
    ("linux_netns", "planned", "candidate", 1, "linux-netns-candidate-1.json.gz"),
    ("linux_netns", "planned", "candidate", 2, "linux-netns-candidate-2.json.gz"),
    ("linux_netns", "planned", "baseline", 2, "linux-netns-baseline-2.json.gz"),
    ("linux_netns", "planned", "baseline", 3, "linux-netns-baseline-3.json.gz"),
    ("linux_netns", "planned", "candidate", 3, "linux-netns-candidate-3.json.gz"),
    ("macos_published_port", "planned", "baseline", 1, "macos-published-port-baseline.json.gz"),
    ("macos_published_port", "planned", "candidate", 1, "macos-published-port-candidate.json.gz"),
]
_next = {"baseline": 4, "candidate": 4}
for _block in range(5):
    for _variant in ("baseline", "candidate", "candidate", "baseline"):
        _run = _next[_variant]
        _next[_variant] += 1
        RUNS.append(("linux_netns", "extension", _variant, _run, f"linux-netns-{_variant}-{_run}.json.gz"))


def nearest_rank(values, q):
    v = sorted(values)
    return v[max(1, math.ceil(q * len(v))) - 1]


def cases(path):
    profile = json.loads(gzip.decompress(path.read_bytes()))
    assert "hook_overhead_ms" in profile["samples"][0], "earlier diagnostic version"
    for case in dict.fromkeys(s["case"] for s in profile["samples"]):
        samples = [s for s in profile["samples"] if s["case"] == case]
        assert len(samples) == profile["samples_per_case"] and all(s["pool_reused"] for s in samples)
        attributed = [s for s in samples if s["attributed"]]
        plain = [s["ms"] for s in samples if not s["attributed"]]
        counts = {k: [] for k in ("round_trips", "lease_validate", "row_read_with_leases")}
        for s in attributed:
            assert abs(sum(c["ms"] for c in s["calls"]) - stages.union_ms(s["calls"])) < 1e-6, "overlapping round trips"
            kinds = [stages.stage(c) for c in s["calls"]]
            counts["round_trips"].append(len(kinds))
            counts["lease_validate"].append(kinds.count("lease_validate"))
            counts["row_read_with_leases"].append(kinds.count("row_read_with_leases"))
        assert all(len(set(v)) == 1 for v in counts.values()), "round trips varied within a case"
        yield case, {
            "attributed": len(attributed),
            "plain": len(plain),
            "round_trips": counts["round_trips"][0],
            "standalone_lease_checks": counts["lease_validate"][0],
            "merged_lease_reads": counts["row_read_with_leases"][0],
            "attributed_minus_hook_p50": statistics.median(s["ms"] - s["hook_overhead_ms"] for s in attributed),
            "plain_p50": statistics.median(plain),
            "plain_p95": nearest_rank(plain, 0.95),
            "plain_ms": plain,
        }


def load():
    for route, group, variant, run, name in RUNS:
        for case, row in cases(HERE / name):
            yield route, group, variant, run, case, row


def runs(writer):
    writer.writerow(["route", "set", "variant", "run", "case", "attributed_samples", "plain_samples", "round_trips",
                     "standalone_lease_checks", "merged_lease_reads", "attributed_minus_hook_ms_p50",
                     "plain_ms_p50", "plain_ms_p95"])
    for route, group, variant, run, case, r in load():
        writer.writerow([route, group, variant, run, case, r["attributed"], r["plain"], r["round_trips"],
                         r["standalone_lease_checks"], r["merged_lease_reads"],
                         f"{r['attributed_minus_hook_p50']:.3f}", f"{r['plain_p50']:.3f}", f"{r['plain_p95']:.3f}"])


def comparison(writer):
    groups = {}
    for route, group, variant, run, case, r in load():
        for key in ((route, group, case), (route, "all", case)):
            groups.setdefault(key, {}).setdefault(variant, []).append(r)
    writer.writerow(["route", "set", "case", "runs_each", "plain_samples_each", "baseline_round_trips",
                     "candidate_round_trips", "baseline_run_p50_median_ms", "candidate_run_p50_median_ms",
                     "delta_ms", "delta_pct", "baseline_run_p50_range_ms", "candidate_run_p50_range_ms",
                     "baseline_pooled_p50_ms", "candidate_pooled_p50_ms",
                     "baseline_pooled_p95_ms", "candidate_pooled_p95_ms"])
    order = {"planned": 0, "extension": 1, "all": 2}
    for (route, group, case) in sorted(groups, key=lambda k: (k[0], order[k[1]])):
        v = groups[(route, group, case)]
        if group == "all" and route != "linux_netns":
            continue
        a, b = v["baseline"], v["candidate"]
        assert len(a) == len(b)
        rt_a, rt_b = {r["round_trips"] for r in a}, {r["round_trips"] for r in b}
        assert len(rt_a) == 1 and len(rt_b) == 1, "round trips varied between runs"
        pa = statistics.median(r["plain_p50"] for r in a)
        pb = statistics.median(r["plain_p50"] for r in b)
        pool_a = [x for r in a for x in r["plain_ms"]]
        pool_b = [x for r in b for x in r["plain_ms"]]
        span = lambda rs: f"{min(r['plain_p50'] for r in rs):.3f}-{max(r['plain_p50'] for r in rs):.3f}"
        writer.writerow([route, group, case, len(a), len(pool_a), rt_a.pop(), rt_b.pop(), f"{pa:.3f}", f"{pb:.3f}",
                         f"{pb - pa:.3f}", f"{100 * (pb - pa) / pa:.1f}", span(a), span(b),
                         f"{statistics.median(pool_a):.3f}", f"{statistics.median(pool_b):.3f}",
                         f"{nearest_rank(pool_a, 0.95):.3f}", f"{nearest_rank(pool_b, 0.95):.3f}"])


def interval(writer, draws=10000, seed=20261209):
    """Run-level bootstrap of the pooled median difference on the Linux route.

    Resamples whole runs with replacement (run medians vary more than samples
    within a run), then takes the median of the pooled unhooked samples.
    """
    import random
    rng = random.Random(seed)
    groups = {}
    for route, group, variant, run, case, r in load():
        if route == "linux_netns":
            groups.setdefault(case, {}).setdefault(variant, []).append(r["plain_ms"])
    writer.writerow(["route", "case", "runs_each", "delta_pooled_p50_ms", "ci95_low_ms", "ci95_high_ms",
                     "delta_pooled_p95_ms", "p95_ci95_low_ms", "p95_ci95_high_ms"])
    for case, v in groups.items():
        a, b = v["baseline"], v["candidate"]
        flat = lambda runs: [x for run in runs for x in run]
        point = statistics.median(flat(b)) - statistics.median(flat(a))
        point95 = nearest_rank(flat(b), 0.95) - nearest_rank(flat(a), 0.95)
        d50, d95 = [], []
        for _ in range(draws):
            ra = flat(rng.choices(a, k=len(a)))
            rb = flat(rng.choices(b, k=len(b)))
            d50.append(statistics.median(rb) - statistics.median(ra))
            d95.append(nearest_rank(rb, 0.95) - nearest_rank(ra, 0.95))
        d50.sort()
        d95.sort()
        lo, hi = int(0.025 * draws), int(0.975 * draws) - 1
        writer.writerow(["linux_netns", case, len(a), f"{point:.3f}", f"{d50[lo]:.3f}", f"{d50[hi]:.3f}",
                         f"{point95:.3f}", f"{d95[lo]:.3f}", f"{d95[hi]:.3f}"])


def stage_breakdown(writer):
    """Per-stage client-observed ms from all Linux attributed samples, pooled."""
    pooled = {}
    for route, group, variant, run, name in RUNS:
        if route != "linux_netns":
            continue
        profile = json.loads(gzip.decompress((HERE / name).read_bytes()))
        for s in profile["samples"]:
            if s["attributed"]:
                pooled.setdefault((s["case"], variant), []).append(s)
    writer.writerow(["route", "case", "variant", "samples", "stage", "round_trips", "ms_p50"])
    for (case, variant), samples in pooled.items():
        per = {k: [] for k in stages.STAGES}
        counts = {k: set() for k in stages.STAGES}
        for s in samples:
            sums = dict.fromkeys(stages.STAGES, 0.0)
            n = dict.fromkeys(stages.STAGES, 0)
            for c in s["calls"]:
                k = stages.stage(c)
                sums[k] += c["ms"]
                n[k] += 1
            for k in stages.STAGES:
                per[k].append(sums[k])
                counts[k].add(n[k])
        for k in stages.STAGES:
            if counts[k] == {0}:
                continue
            assert len(counts[k]) == 1, "stage round trips varied"
            writer.writerow(["linux_netns", case, variant, len(samples), k, counts[k].pop(),
                             f"{statistics.median(per[k]):.3f}"])
        writer.writerow(["linux_netns", case, variant, len(samples), "total_minus_hook", "",
                         f"{statistics.median(s['ms'] - s['hook_overhead_ms'] for s in samples):.3f}"])


if __name__ == "__main__":
    {"runs": runs, "comparison": comparison, "stages": stage_breakdown, "interval": interval}[sys.argv[1]](
        csv.writer(sys.stdout, lineterminator="\n"))
