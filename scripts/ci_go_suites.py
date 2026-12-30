"""Balance complete Go test inventories across isolated CI fixtures.

Run from go/. Timings affect placement only; Go discovery determines coverage.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

# The Flex REDIS_URI checker's list format and leaf rule (#841), shared by the
# Cluster API shards' known failures (#675).
from flex_uri_suite import leaf_failures, read_known

TIMINGS = Path(__file__).with_name("ci_go_timings.json")
TEST_NAME = re.compile(r"(?:Test|Example|Fuzz)\w*")
# The snapshot fixture's gate. Ordinary shards leave it unset, so a test that
# reads it runs only where a snapshot shard selects it (#753).
SNAPSHOT_ENV = "REDIS_SNAPSHOT_URI"
GO_TOKEN = re.compile(r"""
    (?P<comment>//[^\n]*|/\*.*?\*/)
  | (?P<string>`[^`]*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])+')
  | (?P<ident>[A-Za-z_][A-Za-z0-9_]*)
  | (?P<open>[({\[])
  | (?P<close>[)}\]])
  | (?P<newline>\n)
""", re.DOTALL | re.VERBOSE)
DECLARATIONS = {"func", "var", "const", "type", "import"}


def expand_matrix(coverage, shards):
    if shards < 1 or not coverage.get("include"):
        raise ValueError("a nonempty coverage matrix and positive shard count are required")
    return {"include": [dict(row, shard=i, shards=shards)
                        for row in coverage["include"] for i in range(shards)]}


def parse_inventory(output):
    inventory = set()
    packages = set()
    for line in output.splitlines():
        event = json.loads(line)
        package = event.get("Package")
        if package:
            packages.add(package)
        if event.get("Action") != "output":
            continue
        name = event.get("Output", "").strip()
        if TEST_NAME.fullmatch(name):
            if not package:
                raise ValueError("Go listed a test without a package")
            inventory.add((package, name))
    if not inventory or not packages:
        raise ValueError("Go discovery produced no runnable tests")
    return sorted(inventory)


def go_declarations(source):
    """Map each top-level Go declaration's names to the identifiers and strings it uses.

    gofmt starts every top-level declaration on its own line, so only a keyword
    first on a line at depth 0 starts one. A method is keyed by its bare name,
    and a grouped var/const/type shares its references between its names: both
    can only add tests to the snapshot suite, never remove one.
    """
    tokens = [(m.lastgroup, m.group()) for m in GO_TOKEN.finditer(source) if m.lastgroup != "comment"]
    found = {}
    names, idents, strings = [], set(), set()

    def close():
        for name in names:
            entry = found.setdefault(name, (set(), set()))
            entry[0].update(idents)
            entry[1].update(strings)

    depth, line_start, i = 0, True, 0
    while i < len(tokens):
        kind, value = tokens[i]
        if kind == "newline":
            line_start = True
            i += 1
            continue
        if depth == 0 and line_start and kind == "ident" and value in DECLARATIONS:
            close()
            names, idents, strings = [], set(), set()
            j = i + 1
            if value == "func" and j < len(tokens) and tokens[j][1] == "(":
                receiver = 0
                while j < len(tokens):  # skip the receiver: (h *harness)
                    receiver += {"(": 1, ")": -1}.get(tokens[j][1], 0)
                    j += 1
                    if receiver == 0:
                        break
            if value != "import" and j < len(tokens) and tokens[j][0] == "ident":
                names.append(tokens[j][1])
            elif value != "import" and j < len(tokens) and tokens[j][1] == "(":
                group, line = 0, True  # var ( a = ...\n b = ... ): each line's first name
                for kind2, value2 in tokens[j:]:
                    if kind2 == "newline":
                        line = True
                        continue
                    group += {"(": 1, "{": 1, "[": 1, ")": -1, "}": -1, "]": -1}.get(value2, 0)
                    if group == 0:
                        break
                    if line and group == 1 and kind2 == "ident":
                        names.append(value2)
                    line = False
        line_start = False
        if kind == "open":
            depth += 1
        elif kind == "close":
            depth -= 1
        elif kind == "ident":
            idents.add(value)
        elif kind == "string":
            strings.add(value[1:-1])
        i += 1
    close()
    return found


def snapshot_fixture_tests(sources):
    """Test functions whose declarations reach a read of REDIS_SNAPSHOT_URI.

    Any identifier counts as a use (calls, function values, closures, helper
    chains); identifiers in comments and strings do not.
    """
    declarations = {}
    for source in sources:
        for name, (idents, strings) in go_declarations(source).items():
            entry = declarations.setdefault(name, (set(), set()))
            entry[0].update(idents)
            entry[1].update(strings)
    users = {}
    for name, (idents, _) in declarations.items():
        for ident in idents:
            users.setdefault(ident, set()).add(name)
    pending = [name for name, (_, strings) in declarations.items() if SNAPSHOT_ENV in strings]
    reached = set(pending)
    while pending:
        for user in users.get(pending.pop(), ()):
            if user not in reached:
                reached.add(user)
                pending.append(user)
    return {name for name in reached if TEST_NAME.fullmatch(name)}


def package_fixture_tests(directories):
    """(package, test) pairs that need the snapshot fixture, from each package's Go files."""
    selected = set()
    for package, directory in directories.items():
        sources = [path.read_text() for path in sorted(Path(directory).glob("*.go"))]
        selected.update((package, name) for name in snapshot_fixture_tests(sources))
    return selected


def select_suite(inventory, suite, fixture_tests=frozenset()):
    if suite not in ("ordinary", "snapshot"):
        raise ValueError("unknown test suite")
    # Ordinary shards run all of ./.... Snapshot shards keep the previous
    # -run Snapshot scope and add every test that needs the snapshot fixture,
    # whatever its name, since ordinary shards skip those (#753).
    selected = [test for test in inventory
                if suite == "ordinary" or "Snapshot" in test[1] or test in fixture_tests]
    if not selected:
        raise ValueError("test suite is empty")
    return selected


def partition(inventory, shards, timings):
    if shards < 1 or len(inventory) < shards or len(set(inventory)) != len(inventory):
        raise ValueError("shards require distinct tests and at least one test each")
    weights = {test: float(timings.get(test[1], 0.25)) for test in inventory}
    if any(not 0 < value < float("inf") for value in weights.values()):
        raise ValueError("invalid scheduling weight")
    weights = {test: max(0.05, value) for test, value in weights.items()}
    groups, loads = [[] for _ in range(shards)], [0.0] * shards
    for test in sorted(inventory, key=lambda test: (-weights[test], test)):
        index = min(range(shards), key=lambda i: (loads[i], i))
        groups[index].append(test)
        loads[index] += weights[test]
    return [sorted(group) for group in groups], loads


def go_command(package, names, race, timeout="30m"):
    if not names or any(not TEST_NAME.fullmatch(name) for name in names):
        raise ValueError("refusing an empty or invalid test selection")
    command = ["go", "test", "-json", "-v", "-count=1", "-p", "1", f"-timeout={timeout}"]
    if race:
        command.append("-race")
    return command + ["-run", "^(" + "|".join(names) + ")$", package]


def run_shard(args):
    if args.shards < 1 or not 0 <= args.shard < args.shards:
        raise ValueError("shard must be in [0, shards)")
    race = args.suite == "snapshot"
    if not os.environ.get("REDIS_URI"):
        raise ValueError("REDIS_URI must identify the verified Software fixture")
    if race and not os.environ.get("REDIS_SNAPSHOT_URI"):
        raise ValueError("snapshot shards require a dedicated REDIS_SNAPSHOT_URI")
    if not race and os.environ.get("REDIS_SNAPSHOT_URI"):
        raise ValueError("ordinary shards must not run destructive snapshot fixtures")
    # Listing runs TestMain but no tests. Keep it independent of external state.
    listing_env = dict(os.environ)
    for key in ("REDIS_URI", "REDIS_ADMIN_URI", "REDIS_FLEX_URI", "REDIS_SNAPSHOT_URI"):
        listing_env.pop(key, None)
    listing = ["go", "test", "-json", "-p", "1", "-list", "."]
    if race:
        listing.append("-race")
    result = subprocess.run(listing + ["./..."], env=listing_env,
                            text=True, stdout=subprocess.PIPE, check=True)
    fixture_tests = frozenset()
    if race:
        packages = subprocess.run(["go", "list", "-f", "{{.ImportPath}}\t{{.Dir}}", "./..."], env=listing_env,
                                  text=True, stdout=subprocess.PIPE, check=True)
        fixture_tests = package_fixture_tests(dict(line.split("\t", 1) for line in packages.stdout.splitlines()))
    inventory = select_suite(parse_inventory(result.stdout), args.suite, fixture_tests)
    timings = json.loads(TIMINGS.read_text())["seconds"][args.suite]
    groups, loads = partition(inventory, args.shards, timings)
    selected = groups[args.shard]
    print(f"{args.suite} shard {args.shard + 1}/{args.shards}: "
          f"{len(selected)}/{len(inventory)} tests; estimated {loads[args.shard]:.1f}s", flush=True)
    # Only sanitized names/outcomes/timings enter the artifact, never test output.
    digest = hashlib.sha256(json.dumps(groups, separators=(",", ":")).encode()).hexdigest()
    report = {"plan_hash": digest, "suite": args.suite, "shard": args.shard, "shards": args.shards,
              "inventory_count": len(inventory), "estimated_seconds": loads,
              "selected": [dict(package=p, test=n) for p, n in selected], "results": []}
    expected, completed = set(selected), set()
    known = None
    if getattr(args, "known_failures", None):
        known = read_known(args.known_failures)
        # The listed tests this shard runs. They must fail here (#675).
        report["known_failures"] = sorted(t for t in known if t.split("/", 1)[0] in {n for _, n in selected})
        report["leaf_failures"] = []
    # Top-level tests whose own or subtest skip mentioned REDIS_SNAPSHOT_URI.
    # Only this flag is kept from the output, never the output itself.
    mentions, fixture_skips = set(), set()
    # Every test's and subtest's outcome and whether the binary panicked, for
    # the known-failure check. Only names and outcomes enter the report.
    outcomes, panicked, failed_packages = {}, False, []
    args.report.parent.mkdir(parents=True, exist_ok=True)
    try:
        # Packages stay sequential on this shard's database. No t.Parallel changes.
        for package in sorted({p for p, _ in selected}):
            names = [name for p, name in selected if p == package]
            command = go_command(package, names, race, getattr(args, "test_timeout", "30m"))
            process = subprocess.Popen(command, text=True, stdout=subprocess.PIPE)
            outcome = outcomes.setdefault(package, {})
            try:
                for line in process.stdout:
                    event = json.loads(line)
                    sys.stdout.write(event.get("Output", ""))
                    sys.stdout.flush()
                    name, action = event.get("Test", ""), event.get("Action")
                    if action == "output" and event.get("Output", "").startswith("panic: "):
                        panicked = True
                    if name and action == "output" and SNAPSHOT_ENV in event.get("Output", ""):
                        mentions.add(name)
                    if name in mentions and action == "skip":
                        fixture_skips.add(name.split("/", 1)[0])
                    if name and action in ("pass", "skip", "fail"):
                        outcome[name] = action
                    if name and "/" not in name and action in ("pass", "skip", "fail"):
                        completed.add((package, name))
                        result = dict(package=package, test=name, action=action, seconds=event.get("Elapsed", 0))
                        if name in fixture_skips:
                            result["snapshot_fixture_skip"] = True
                        report["results"].append(result)
                code = process.wait()
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait()
                process.stdout.close()
            if code and known is None:
                return code
            if code:
                # Known failures make go test fail: check them after every package ran.
                failed_packages.append(package)
        if completed != expected:
            raise ValueError(f"test execution inventory mismatch: "
                             f"missing={sorted(expected - completed)}, unexpected={sorted(completed - expected)}")
        report["complete"] = True
        if known is None:
            return 0
        leaves = [(p, t) for p in sorted(outcomes) for t in leaf_failures(outcomes[p])]
        report["leaf_failures"] = [dict(package=p, test=t) for p, t in leaves]
        report["panicked"] = panicked
        return check_known_failures(report, known, failed_packages)
    finally:
        args.report.write_text(json.dumps(report, indent=2) + "\n")


def check_known_failures(report, known, failed_packages=()):
    """0 when a shard's leaf failures are exactly the listed ones it ran, else 1.

    As in flex_uri_suite.py: any other failure fails the shard, and so does a
    listed test that passed or was skipped (prune the list when its bug is
    fixed). A panic, or a failed package without a failed test, always fails.
    """
    leaves = {e["test"] for e in report["leaf_failures"]}
    unexpected = sorted(t for t in leaves if t not in known)
    stale = sorted(t for t in report["known_failures"] if t not in leaves)
    silent = sorted(p for p in failed_packages if not any(e["package"] == p for e in report["leaf_failures"]))
    for t in sorted(leaves & set(known)):
        print(f"known failure (expected): {t}: {known[t]}")
    for t in unexpected:
        print(f"::error::unexpected failure: {t}")
    for t in stale:
        print(f"::error::known failure no longer fails; remove it from the list: {t}")
    for p in silent:
        print(f"::error::{p} failed without a failed test")
    if report.get("panicked"):
        print("::error::a test binary panicked; known failures don't cover a panic")
    return 1 if unexpected or stale or silent or report.get("panicked") else 0


def verify_reports(directory, known=None):
    """Check a complete 3 ordinary + 4 snapshot report set.

    known (from read_known) admits the listed leaf failures, and requires
    every listed test to run on some shard and fail wherever it ran (#675).
    """
    reports = [json.loads(path.read_text()) for path in directory.rglob("ci-*.json")]
    if len(reports) != 7:
        raise ValueError("expected three ordinary and four snapshot shard reports")
    for suite, count in (("ordinary", 3), ("snapshot", 4)):
        group = [report for report in reports if report["suite"] == suite]
        if (len(group) != count or {r["shard"] for r in group} != set(range(count))
                or any(r["shards"] != count or not r.get("complete") for r in group)):
            raise ValueError(f"{suite}: incomplete or duplicate shards")
        if len({r["plan_hash"] for r in group}) != 1 or len({r["inventory_count"] for r in group}) != 1:
            raise ValueError(f"{suite}: inconsistent discovery or shard plan")
        selected = [(entry["package"], entry["test"]) for r in group for entry in r["selected"]]
        if len(selected) != len(set(selected)) or len(selected) != group[0]["inventory_count"]:
            raise ValueError(f"{suite}: missing or duplicate test coverage")
        for report in group:
            expected = {(e["package"], e["test"]) for e in report["selected"]}
            completed = {(e["package"], e["test"]) for e in report["results"]}
            failed = {(e["package"], e["test"]) for e in report["results"] if e["action"] == "fail"}
            if completed != expected or any(e["action"] not in ("pass", "skip", "fail") for e in report["results"]):
                raise ValueError(f"{suite}: execution did not complete its selected tests")
            if failed and known is None:
                raise ValueError(f"{suite}: execution did not complete its selected tests")
            if known is not None:
                verify_known_failures(suite, report, known, failed)
        skipped = sum(e["action"] == "skip" for r in group for e in r["results"])
        failed = sum(e["action"] == "fail" for r in group for e in r["results"])
        print(f"{suite}: {len(selected)} unique tests completed, {skipped} skipped (reported explicitly)"
              + (f", {failed} known failures" if known is not None else ""))
    if known is not None:
        ran = {e["test"] for r in reports for e in r["selected"]}
        missing = sorted(t for t in known if t.split("/", 1)[0] not in ran)
        if missing:
            raise ValueError(f"known failures that no shard runs; remove them from the list: {missing}")
    # A test that skipped for the snapshot fixture on an ordinary shard must
    # run on a snapshot shard, or no shard runs it (#753).
    needed = {(e["package"], e["test"]) for r in reports if r["suite"] == "ordinary"
              for e in r["results"] if e.get("snapshot_fixture_skip")}
    covered = {(e["package"], e["test"]) for r in reports if r["suite"] == "snapshot" for e in r["selected"]}
    if needed - covered:
        raise ValueError(f"tests skipped for {SNAPSHOT_ENV} on ordinary shards that no snapshot shard runs: "
                         f"{sorted(needed - covered)}")


def verify_known_failures(suite, report, known, failed):
    """A shard's failures must be exactly the listed tests it selected."""
    if "leaf_failures" not in report or report.get("panicked") is not False:
        raise ValueError(f"{suite} shard {report['shard']}: no known-failure check (or a panic)")
    names = {e["test"] for e in report["selected"]}
    if report["known_failures"] != sorted(t for t in known if t.split("/", 1)[0] in names):
        raise ValueError(f"{suite} shard {report['shard']}: checked against a different known-failures list")
    leaves = {(e["package"], e["test"]) for e in report["leaf_failures"]}
    unexpected = sorted(t for _, t in leaves if t not in known)
    stale = sorted(set(report["known_failures"]) - {t for _, t in leaves})
    # Each failed top-level test needs a listed leaf failure under it.
    unexplained = sorted(t for p, t in failed
                         if not any(lp == p and (lt == t or lt.startswith(t + "/")) for lp, lt in leaves))
    if unexpected or stale or unexplained:
        raise ValueError(f"{suite} shard {report['shard']}: unexpected={unexpected}, "
                         f"no longer failing={stale}, failed without a listed leaf={unexplained}")


def collect_timings(directories, minimum=1.0):
    """Each suite's maximum top-level seconds per test name across complete report sets.

    Each directory holds one architecture's shard reports and must pass
    verify_reports. Tests under the minimum keep partition's default weight.
    """
    if not directories:
        raise ValueError("at least one report directory is required")
    seconds = {"snapshot": {}, "ordinary": {}}
    for directory in directories:
        verify_reports(directory)
        for path in directory.rglob("ci-*.json"):
            report = json.loads(path.read_text())
            tests = seconds[report["suite"]]
            for entry in report["results"]:
                value = float(entry["seconds"])
                if not 0 <= value < float("inf"):
                    raise ValueError(f"invalid elapsed time for {entry['test']}")
                tests[entry["test"]] = max(tests.get(entry["test"], 0.0), value)
    return {suite: {test: round(value, 2) for test, value in sorted(tests.items()) if value >= minimum}
            for suite, tests in seconds.items()}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    matrix = commands.add_parser("matrix")
    matrix.add_argument("--coverage", required=True, type=json.loads)
    matrix.add_argument("--shards", required=True, type=int)
    run = commands.add_parser("run")
    run.add_argument("--suite", required=True, choices=("ordinary", "snapshot"))
    run.add_argument("--shard", required=True, type=int)
    run.add_argument("--shards", required=True, type=int)
    run.add_argument("--report", required=True, type=Path)
    run.add_argument("--test-timeout", default="30m", help="Go package test timeout")
    run.add_argument("--known-failures", type=Path,
                     help="leaf tests that must fail on this fixture (flex_uri_known_failures.txt format)")
    verify = commands.add_parser("verify")
    verify.add_argument("--reports", required=True, type=Path)
    verify.add_argument("--known-failures", type=Path)
    refresh = commands.add_parser("timings", help=f"rewrite {TIMINGS.name} from downloaded shard reports")
    refresh.add_argument("--reports", required=True, type=Path, nargs="+",
                         help="one directory of complete shard reports per architecture")
    refresh.add_argument("--source-run", required=True)
    refresh.add_argument("--description", required=True)
    refresh.add_argument("--output", type=Path, default=TIMINGS)
    args = parser.parse_args()
    if args.command == "timings":
        timings = {"source_run": args.source_run, "description": args.description,
                   "seconds": collect_timings(args.reports)}
        args.output.write_text(json.dumps(timings, indent=2) + "\n")
        return 0
    if args.command == "matrix":
        print(json.dumps(expand_matrix(args.coverage, args.shards), separators=(",", ":")))
        return 0
    if args.command == "verify":
        verify_reports(args.reports, read_known(args.known_failures) if args.known_failures else None)
        return 0
    return run_shard(args)


if __name__ == "__main__":
    raise SystemExit(main())
