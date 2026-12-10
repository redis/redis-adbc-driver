#!/usr/bin/env python3
"""Compare baseline, both-checks and first-check TestSnapshotPointStageProfile runs.

`compare.py runs` writes one CSV row per route, variant, run and case;
`compare.py comparison` writes each variant per route and case with its
difference from the baseline; `compare.py interval` writes run-level bootstrap
intervals for the Linux pooled median and p95 of each pair; `compare.py paired`
(post hoc) writes within-block differences of run medians; `compare.py stages`
writes each driver stage's median from all Linux attributed samples. Offline
only. Per-file parsing and stage rules come from ../compare.py and
../../point-stage-attribution/summarize.py.
"""
import csv
import importlib.util
import itertools
from pathlib import Path
import random
import statistics
import sys

HERE = Path(__file__).parent
_spec = importlib.util.spec_from_file_location("round1", HERE.parent / "compare.py")
round1 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(round1)
nearest_rank = round1.nearest_rank

VARIANTS = ("baseline", "both", "first")
PAIRS = (("baseline", "both"), ("baseline", "first"), ("both", "first"))


def declared_order():
    """The order declared before the first run: five repetitions of all six
    orders of the three variants on the Linux route, then two macOS blocks."""
    n = dict.fromkeys(VARIANTS, 0)
    for _ in range(5):
        for order in itertools.permutations(VARIANTS):
            for v in order:
                n[v] += 1
                yield "linux_netns", v, n[v], f"linux-netns-{v}-{n[v]}.json.gz"
    m = dict.fromkeys(VARIANTS, 0)
    for order in (VARIANTS, tuple(reversed(VARIANTS))):
        for v in order:
            m[v] += 1
            yield "macos_published_port", v, m[v], f"macos-published-port-{v}-{m[v]}.json.gz"


RUNS = list(declared_order())


def load():
    for route, variant, run, name in RUNS:
        for case, row in round1.cases(HERE / name):
            yield route, variant, run, case, row


def runs(writer):
    writer.writerow(["route", "variant", "run", "case", "attributed_samples", "plain_samples", "round_trips",
                     "standalone_lease_checks", "merged_lease_reads", "attributed_minus_hook_ms_p50",
                     "plain_ms_p50", "plain_ms_p95"])
    for route, variant, run, case, r in load():
        writer.writerow([route, variant, run, case, r["attributed"], r["plain"], r["round_trips"],
                         r["standalone_lease_checks"], r["merged_lease_reads"],
                         f"{r['attributed_minus_hook_p50']:.3f}", f"{r['plain_p50']:.3f}", f"{r['plain_p95']:.3f}"])


def grouped():
    groups = {}
    for route, variant, run, case, r in load():
        groups.setdefault((route, case), {}).setdefault(variant, []).append(r)
    return groups


def comparison(writer):
    writer.writerow(["route", "case", "variant", "runs", "plain_samples", "round_trips", "standalone_lease_checks",
                     "merged_lease_reads", "run_p50_median_ms", "pooled_p50_ms", "pooled_p95_ms",
                     "delta_pooled_p50_vs_baseline_ms", "delta_pooled_p95_vs_baseline_ms"])
    for (route, case), v in grouped().items():
        pooled = {k: [x for r in rs for x in r["plain_ms"]] for k, rs in v.items()}
        base50 = statistics.median(pooled["baseline"])
        base95 = nearest_rank(pooled["baseline"], 0.95)
        for variant in VARIANTS:
            rs = v[variant]
            shape = {(r["round_trips"], r["standalone_lease_checks"], r["merged_lease_reads"]) for r in rs}
            assert len(shape) == 1, "round trips varied between runs"
            rt, lease, merged = shape.pop()
            p50 = statistics.median(pooled[variant])
            p95 = nearest_rank(pooled[variant], 0.95)
            writer.writerow([route, case, variant, len(rs), len(pooled[variant]), rt, lease, merged,
                             f"{statistics.median(r['plain_p50'] for r in rs):.3f}", f"{p50:.3f}", f"{p95:.3f}",
                             f"{p50 - base50:.3f}", f"{p95 - base95:.3f}"])


def interval(writer, draws=10000, seed=20261210):
    """Run-level bootstrap of pooled median and p95 differences, Linux route.

    Resamples whole runs with replacement within each variant, then compares the
    pooled unhooked samples. The same draws serve every pair of a case.
    """
    rng = random.Random(seed)
    writer.writerow(["route", "case", "pair", "runs_each", "delta_pooled_p50_ms", "ci95_low_ms", "ci95_high_ms",
                     "delta_pooled_p95_ms", "p95_ci95_low_ms", "p95_ci95_high_ms"])
    flat = lambda runs: [x for run in runs for x in run]
    for (route, case), v in grouped().items():
        if route != "linux_netns":
            continue
        samples = {k: [r["plain_ms"] for r in rs] for k, rs in v.items()}
        d50 = {p: [] for p in PAIRS}
        d95 = {p: [] for p in PAIRS}
        for _ in range(draws):
            drawn = {k: flat(rng.choices(runs, k=len(runs))) for k, runs in samples.items()}
            m50 = {k: statistics.median(x) for k, x in drawn.items()}
            m95 = {k: nearest_rank(x, 0.95) for k, x in drawn.items()}
            for a, b in PAIRS:
                d50[(a, b)].append(m50[b] - m50[a])
                d95[(a, b)].append(m95[b] - m95[a])
        lo, hi = int(0.025 * draws), int(0.975 * draws) - 1
        for a, b in PAIRS:
            pa, pb = flat(samples[a]), flat(samples[b])
            x50, x95 = sorted(d50[(a, b)]), sorted(d95[(a, b)])
            writer.writerow([route, case, f"{b}-{a}", len(samples[a]),
                             f"{statistics.median(pb) - statistics.median(pa):.3f}", f"{x50[lo]:.3f}", f"{x50[hi]:.3f}",
                             f"{nearest_rank(pb, 0.95) - nearest_rank(pa, 0.95):.3f}", f"{x95[lo]:.3f}",
                             f"{x95[hi]:.3f}"])


def paired(writer):
    """Post hoc: within-block differences of run medians, Linux route.

    Run k of every variant ran in the same block of three, so each block gives
    one difference per pair. Added after reading the pooled results.
    """
    p50 = {}
    for route, variant, run, case, r in load():
        if route == "linux_netns":
            p50[(case, variant, run)] = r["plain_p50"]
    writer.writerow(["route", "case", "pair", "blocks", "median_block_delta_ms", "blocks_lower"])
    for case in dict.fromkeys(k[0] for k in p50):
        blocks = sorted({k[2] for k in p50 if k[0] == case})
        for a, b in PAIRS:
            d = [p50[(case, b, k)] - p50[(case, a, k)] for k in blocks]
            writer.writerow(["linux_netns", case, f"{b}-{a}", len(d), f"{statistics.median(d):.3f}",
                             sum(x < 0 for x in d)])


def stage_breakdown(writer):
    saved = round1.RUNS
    round1.RUNS = [(route, "three-way", variant, run, f"three-way/{name}") for route, variant, run, name in RUNS]
    try:
        round1.stage_breakdown(writer)
    finally:
        round1.RUNS = saved


if __name__ == "__main__":
    {"runs": runs, "comparison": comparison, "interval": interval, "paired": paired,
     "stages": stage_breakdown}[sys.argv[1]](
        csv.writer(sys.stdout, lineterminator="\n"))
