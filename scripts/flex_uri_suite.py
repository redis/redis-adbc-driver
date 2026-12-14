#!/usr/bin/env python3
# Copyright (c) 2026 ADBC Drivers Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#         http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Check a `go test -json` log of the REDIS_URI suite on a Flex database (#841).

A known failure is a leaf test (one with no failed subtest) listed, by its
full name, in the known-failures file. The run passes only when its leaf
failures are exactly the known ones: any other failure fails it, and so does
a listed test that passed, was skipped or didn't run, so that the list is
pruned when a bug is fixed. A panic (go test's timeout is one), a test
without a result and a package failure without a failed test always fail the
run. Known failures are never skipped: they run and are expected to fail.
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import Counter
from pathlib import Path

# The most output lines printed for each unexpected failure.
OUTPUT_LINES = 200


def read_known(path: Path) -> dict[str, str]:
    known: dict[str, str] = {}
    for number, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        name, _, reason = line.partition(" ")
        if not name.startswith("Test") or not reason.strip():
            raise SystemExit(f"{path}:{number}: want '<TestName[/subtest]> <reason>', got {raw!r}")
        if name in known:
            raise SystemExit(f"{path}:{number}: {name} is listed twice")
        known[name] = reason.strip()
    return known


def read_log(path: Path):
    outcome: dict[str, str] = {}
    elapsed: dict[str, float] = {}
    output: dict[str, list[str]] = {}
    package = None
    package_output: list[str] = []
    for number, raw in enumerate(path.read_text(encoding="utf-8", errors="replace").splitlines(), 1):
        if not raw.startswith("{"):
            package_output.append(raw)
            continue
        try:
            event = json.loads(raw)
        except json.JSONDecodeError:
            package_output.append(raw)
            continue
        test, action = event.get("Test"), event.get("Action")
        if test is None:
            if action in ("pass", "fail", "skip"):
                package = action
            elif action == "output":
                package_output.append(event.get("Output", "").rstrip("\n"))
            continue
        if action in ("pass", "fail", "skip"):
            outcome[test] = action
            if isinstance(event.get("Elapsed"), (int, float)):
                elapsed[test] = event["Elapsed"]
        elif action == "run":
            outcome.setdefault(test, "running")
        elif action == "output":
            output.setdefault(test, []).append(event.get("Output", "").rstrip("\n"))
    return outcome, elapsed, output, package, package_output


def leaf_failures(outcome: dict[str, str]) -> list[str]:
    failed = sorted(t for t, a in outcome.items() if a == "fail")
    return [t for t in failed if not any(o.startswith(t + "/") for o in failed)]


def check(args: argparse.Namespace) -> int:
    known = read_known(args.known)
    outcome, elapsed, output, package, package_output = read_log(args.log)
    leaves = leaf_failures(outcome)
    unexpected = [t for t in leaves if t not in known]
    stale = {t: outcome.get(t, "not run") for t in known if t not in leaves}
    if args.partial:
        # A selective run (-run): only listed tests that ran can be stale.
        stale = {t: a for t, a in stale.items() if a != "not run"}
    unfinished = sorted(t for t, a in outcome.items() if a == "running")
    # A panic, including go test's timeout panic, ends the test binary: the
    # tests after it never ran, even if the panicking test is a known failure.
    panics = [o for lines in [package_output, *output.values()] for o in lines if o.startswith("panic: ")]
    top = Counter(a for t, a in outcome.items() if "/" not in t)
    every = Counter(outcome.values())

    lines = [
        "# Flex REDIS_URI suite",
        "",
        f"- Package: {package or 'no result (killed or timed out?)'}",
        f"- Top-level tests: {top['pass']} passed, {top['skip']} skipped, {top['fail']} failed",
        f"- With subtests: {every['pass']} passed, {every['skip']} skipped, {every['fail']} failed",
        f"- Leaf failures: {len(leaves)}, of which known: {len(leaves) - len(unexpected)}",
    ]
    if unexpected:
        lines += ["", "## Unexpected failures", ""]
        for t in unexpected:
            lines.append(f"- `{t}`")
            tail = [o for o in output.get(t, []) if o.strip() and not o.startswith(("=== ", "--- "))][-8:]
            lines += [f"    {o.strip()}" for o in tail]
    if stale:
        lines += ["", "## Known failures that no longer fail", "",
                  "Remove them from the known-failures file, with the issue that fixed them.", ""]
        lines += [f"- `{t}` ({a}): {known[t]}" for t, a in sorted(stale.items())]
    known_seen = [t for t in leaves if t in known]
    if known_seen:
        lines += ["", "## Known failures (expected)", ""]
        lines += [f"- `{t}`: {known[t]}" for t in known_seen]
    if unfinished:
        lines += ["", "## Tests without a result", ""] + [f"- `{t}`" for t in unfinished]
    if panics:
        lines += ["", "## Panics", ""] + [f"    {o}" for o in panics[:10]]
    if package == "fail" and not leaves:
        lines += ["", "## Package output", ""] + [f"    {o}" for o in package_output[-30:]]
    text = "\n".join(lines) + "\n"
    print(text, end="")
    if args.summary:
        args.summary.write_text(text, encoding="utf-8")
    # The log (not the summary or the results) gets each unexpected failure's
    # output, bounded, for diagnosis.
    for t in unexpected:
        tail = output.get(t, [])[-OUTPUT_LINES:]
        print(f"\n--- output of {t} (last {len(tail)} lines)")
        print("\n".join(tail))
    if args.results:
        # Names, outcomes and timings only, never test output.
        results = {
            "package": package,
            "known": sorted(known),
            "unexpected": unexpected,
            "stale": dict(sorted(stale.items())),
            "unfinished": unfinished,
            "panicked": bool(panics),
            "tests": [{"test": t, "outcome": outcome[t], "elapsed": elapsed.get(t)} for t in sorted(outcome)],
        }
        args.results.write_text(json.dumps(results, indent=1) + "\n", encoding="utf-8")

    ok = package is not None and not unexpected and not stale and not unfinished and not panics
    if package == "fail" and not leaves:
        ok = False
    return 0 if ok else 1


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    c = sub.add_parser("check", help="compare a test2json log with the known failures")
    c.add_argument("log", type=Path)
    c.add_argument("--known", type=Path, required=True)
    c.add_argument("--summary", type=Path, help="write the Markdown summary here")
    c.add_argument("--results", type=Path, help="write names, outcomes and timings (no output) here as JSON")
    c.add_argument("--partial", action="store_true", help="a selective (-run) run: ignore listed tests that didn't run")
    c.set_defaults(func=check)
    args = parser.parse_args(argv)
    return args.func(args)


if __name__ == "__main__":
    sys.exit(main())
