"""Protect shard completeness, balancing and real runner failure propagation."""
import argparse
from contextlib import redirect_stdout
import copy
import io
import itertools
import json
import os
from pathlib import Path
import tempfile
import textwrap
import unittest
from unittest.mock import patch

import ci_go_suites as suites

GO_PACKAGE = Path(__file__).resolve().parents[1] / "go"


class ShardTests(unittest.TestCase):
    def test_matrix_preserves_each_architecture_and_every_shard(self):
        rows = [{"arch": "amd64", "runner": "x", "integrations": True},
                {"arch": "arm64", "runner": "y", "integrations": False}]
        matrix = suites.expand_matrix({"include": rows}, 4)["include"]
        self.assertEqual(len(matrix), 8)
        for row in rows:
            self.assertEqual([r["shard"] for r in matrix if r["arch"] == row["arch"]], list(range(4)))
            self.assertTrue(all({k: r[k] for k in row} == row for r in matrix if r["arch"] == row["arch"]))

    def test_inventory_uses_go_packages_and_keeps_examples_and_fuzz_seeds(self):
        events = [dict(Action="output", Package=p, Output=n + "\n")
                  for p, n in (("p", "TestOne"), ("p", "Example"), ("p", "FuzzData"),
                               ("p", "BenchmarkIgnored"), ("q", "TestOne"), ("q", "ok  q"))]
        actual = suites.parse_inventory("\n".join(map(json.dumps, events)))
        self.assertEqual(actual, [("p", "Example"), ("p", "FuzzData"), ("p", "TestOne"), ("q", "TestOne")])
        with self.assertRaises(ValueError):
            suites.parse_inventory('{}\n')

    def test_new_tests_run_once_in_each_applicable_original_suite(self):
        inventory = [("p", f"TestNew{i}") for i in range(30)] + [("p", f"TestSnapshotNew{i}") for i in range(30)]
        for suite, count in (("ordinary", 3), ("snapshot", 4)):
            selected = suites.select_suite(inventory, suite)
            groups, loads = suites.partition(selected, count, {})
            flattened = list(itertools.chain.from_iterable(groups))
            self.assertEqual(sorted(flattened), sorted(selected))
            self.assertEqual(len(flattened), len(set(flattened)))
            self.assertEqual(groups, suites.partition(list(reversed(selected)), count, {})[0])
            self.assertLessEqual(max(loads) - min(loads), 0.25)
        self.assertEqual(len(suites.select_suite(inventory, "ordinary")), 60)
        self.assertEqual(len(suites.select_suite(inventory, "snapshot")), 30)

    def test_snapshot_suite_adds_fixture_tests_whatever_their_names(self):
        inventory = [("p", "TestSnapshotNamed"), ("p", "TestLiveSchemaRename"), ("p", "TestUnit"), ("q", "TestLiveSchemaRename")]
        fixture = {("p", "TestLiveSchemaRename")}
        self.assertEqual(suites.select_suite(inventory, "snapshot", fixture),
                         [("p", "TestSnapshotNamed"), ("p", "TestLiveSchemaRename")])
        self.assertEqual(suites.select_suite(inventory, "ordinary", fixture), inventory)

    def test_fixture_scan_follows_helpers_closures_values_methods_and_groups(self):
        source = textwrap.dedent('''
            package p

            import "os"

            // TestCommentOnly mentions newSnapshotHarness only in comments and strings.
            func newSnapshotHarness(t *testing.T) *h {
                if os.Getenv("REDIS_SNAPSHOT_URI") == "" {
                    t.Skip("set REDIS_SNAPSHOT_URI to a disposable Redis Software database")
                }
                return &h{}
            }

            func liveSchemaHarness(t *testing.T) *h { return newSnapshotHarness(t) }

            func (x *h) reopen(t *testing.T) *h { return liveSchemaHarness(t) }

            var cases = []struct{ open func(*testing.T) *h }{
                {open: newSnapshotHarness},
            }

            var (
                snapshotOpen = newSnapshotHarness
            )

            type opener func(*testing.T) *h

            const lua = `
            func TestRaw(t *testing.T) { newSnapshotHarness(t) }
            `

            func TestDirect(t *testing.T) { newSnapshotHarness(t) }
            func TestHelperChain(t *testing.T) { liveSchemaHarness(t) }
            func TestClosure(t *testing.T) { t.Run("x", func(t *testing.T) { liveSchemaHarness(t) }) }
            func TestFunctionValue(t *testing.T) { for _, c := range cases { c.open(t) } }
            func TestGroupVar(t *testing.T) { snapshotOpen(t) }
            func TestMethod(t *testing.T) { var x *h; x.reopen(t) }
            func TestDirectEnv(t *testing.T) { _ = os.Getenv("REDIS_SNAPSHOT_URI") }
            func TestCommentOnly(t *testing.T) { // newSnapshotHarness(t)
                /* liveSchemaHarness(t) */ _ = "newSnapshotHarness"
            }
            func TestUnrelated(t *testing.T) { var f opener; _ = f; _ = lua }
            func TestBraces(t *testing.T) { _ = map[string]interface{}{"}": `{`, "\\"}": '}'} }
            func TestAfterBraces(t *testing.T) { liveSchemaHarness(t) }
        ''')
        self.assertEqual(suites.snapshot_fixture_tests([source]), {
            "TestDirect", "TestHelperChain", "TestClosure", "TestFunctionValue", "TestGroupVar",
            "TestMethod", "TestDirectEnv", "TestAfterBraces"})
        # Declarations in another file of the same package count too.
        other = "package p\n\nfunc TestOtherFile(t *testing.T) { liveSchemaHarness(t) }\n"
        self.assertIn("TestOtherFile", suites.snapshot_fixture_tests([source, other]))
        self.assertEqual(suites.snapshot_fixture_tests([other]), set())

    @unittest.skipUnless(GO_PACKAGE.is_dir(), "needs the repository's go/ package")
    def test_repository_fixture_tests_that_lack_snapshot_in_their_names_are_selected(self):
        # #753: these used the snapshot fixture but ran on no CI shard.
        found = suites.package_fixture_tests({"github.com/adbc-drivers/redis/go": GO_PACKAGE})
        names = {name for _, name in found}
        for name in ("TestManagedCandidatePagesBoundedAndComplete", "TestManagedSingleGenerationDirectoryScan",
                     "TestManagedDirectoryPagesRetainTail", "TestNativeReaderHashVisibility",
                     "TestManagedStatementTimeoutSQL", "TestStatementTimeoutStreamLifetime"):
            self.assertIn(name, names)
        self.assertGreaterEqual(sum(n.startswith("TestLiveSchema") for n in names), 8)
        self.assertGreaterEqual(sum("Snapshot" not in n for n in names), 100)
        self.assertNotIn("TestPostgresTypeNames", names)

    def test_long_tests_land_on_distinct_shards_and_invalid_plans_fail(self):
        tests = [("p", f"Test{i}") for i in range(12)]
        weights = {f"Test{i}": 100 - i for i in range(4)}
        groups, _ = suites.partition(tests, 4, weights)
        self.assertTrue(all(sum(name in weights for _, name in group) == 1 for group in groups))
        for inventory, count in (([], 3), (tests, 0), (tests + tests, 3)):
            with self.assertRaises(ValueError):
                suites.partition(inventory, count, {})

    def test_command_keeps_race_uncached_sequential_packages_and_exact_names(self):
        for race in (True, False):
            cmd = suites.go_command("p", ["TestOne", "TestSnapshotTwo"], race)
            self.assertIn("-count=1", cmd)
            self.assertIn("-timeout=30m", cmd)
            self.assertEqual(cmd[cmd.index("-p") + 1], "1")
            self.assertEqual("-race" in cmd, race)
            self.assertEqual(cmd[-3:], ["-run", "^(TestOne|TestSnapshotTwo)$", "p"])
        with self.assertRaises(ValueError):
            suites.go_command("p", [], False)

    def test_execution_reports_catch_silent_zero_test_success_and_preserve_failure(self):
        listing = json.dumps(dict(Action="output", Package="p", Output="TestOne\n"))
        for action, code, expected in (("pass", 0, 0), ("skip", 0, 0), ("fail", 1, 1), (None, 0, ValueError)):
            with self.subTest(action=action), tempfile.TemporaryDirectory() as directory:
                args = argparse.Namespace(suite="ordinary", shard=0, shards=1, report=Path(directory)/"ci-ordinary.json")
                process = unittest.mock.Mock()
                process.stdout = io.StringIO(json.dumps(dict(Action=action, Test="TestOne")) + "\n" if action else "")
                process.wait.return_value = code
                process.poll.return_value = code
                with patch.dict(os.environ, {"REDIS_URI": "rediss://test:secret@localhost:1"}, clear=True), \
                     patch.object(suites.subprocess, "run", return_value=argparse.Namespace(stdout=listing)), \
                     patch.object(suites.subprocess, "Popen", return_value=process), \
                     patch.object(suites, "TIMINGS") as timings:
                    timings.read_text.return_value = '{"seconds":{"ordinary":{}}}'
                    if expected is ValueError:
                        with self.assertRaises(ValueError):
                            suites.run_shard(args)
                    else:
                        self.assertEqual(suites.run_shard(args), expected)
                report = json.loads(args.report.read_text())
                self.assertEqual(report.get("complete", False), code == 0 and action is not None)
                self.assertNotIn("secret", args.report.read_text())

    def run_listed(self, suite, events, listing, packages="", env=None):
        """run_shard with a fake go test -list / go list and one fake package run."""
        with tempfile.TemporaryDirectory() as directory:
            args = argparse.Namespace(suite=suite, shard=0, shards=1, report=Path(directory) / f"ci-{suite}.json")
            process = unittest.mock.Mock()
            process.stdout = io.StringIO("".join(json.dumps(e) + "\n" for e in events))
            process.wait.return_value = process.poll.return_value = 0
            listed = "\n".join(json.dumps(dict(Action="output", Package="p", Output=n + "\n")) for n in listing)
            def run(command, **kwargs):
                return argparse.Namespace(stdout=packages if command[:2] == ["go", "list"] else listed)
            with patch.dict(os.environ, env or {"REDIS_URI": "rediss://test:secret@localhost:1"}, clear=True), \
                 patch.object(suites.subprocess, "run", side_effect=run), \
                 patch.object(suites.subprocess, "Popen", return_value=process) as popen, \
                 patch.object(suites, "TIMINGS") as timings:
                timings.read_text.return_value = json.dumps({"seconds": {suite: {}}})
                self.assertEqual(suites.run_shard(args), 0)
            text = args.report.read_text()
            self.assertNotIn("secret", text)
            return json.loads(text), popen

    def test_ordinary_shards_flag_tests_skipped_for_the_snapshot_fixture(self):
        events = [dict(Action="output", Test="TestFixture",
                       Output="    x_test.go:5: set REDIS_SNAPSHOT_URI to a disposable Redis Software database\n"),
                  dict(Action="skip", Test="TestFixture"),
                  dict(Action="output", Test="TestParent/case", Output="    needs REDIS_SNAPSHOT_URI\n"),
                  dict(Action="skip", Test="TestParent/case"), dict(Action="pass", Test="TestParent"),
                  dict(Action="output", Test="TestOtherGate", Output="    set REDIS_FLEX_URI\n"),
                  dict(Action="skip", Test="TestOtherGate"),
                  dict(Action="output", Test="TestMentions", Output="    REDIS_SNAPSHOT_URI is unset; ran anyway\n"),
                  dict(Action="pass", Test="TestMentions")]
        report, _ = self.run_listed("ordinary", events, ["TestFixture", "TestParent", "TestOtherGate", "TestMentions"])
        flags = {e["test"]: e.get("snapshot_fixture_skip", False) for e in report["results"]}
        self.assertEqual(flags, {"TestFixture": True, "TestParent": True, "TestOtherGate": False, "TestMentions": False})
        self.assertNotIn("disposable", json.dumps(report))

    def test_snapshot_shards_select_fixture_tests_from_package_sources(self):
        with tempfile.TemporaryDirectory() as package:
            (Path(package) / "x_test.go").write_text(textwrap.dedent('''
                package p

                func newSnapshotHarness(t *testing.T) { _ = os.Getenv("REDIS_SNAPSHOT_URI") }

                func TestLiveSchemaX(t *testing.T) { newSnapshotHarness(t) }
                func TestUnit(t *testing.T) {}
            '''))
            events = [dict(Action="pass", Test=n) for n in ("TestLiveSchemaX", "TestSnapshotA")]
            report, popen = self.run_listed(
                "snapshot", events, ["TestLiveSchemaX", "TestSnapshotA", "TestUnit"], packages=f"p\t{package}\n",
                env={"REDIS_URI": "rediss://test:secret@localhost:1", "REDIS_SNAPSHOT_URI": "rediss://test:secret@localhost:1"})
        self.assertEqual([e["test"] for e in report["selected"]], ["TestLiveSchemaX", "TestSnapshotA"])
        self.assertEqual(popen.call_args.args[0][-3:], ["-run", "^(TestLiveSchemaX|TestSnapshotA)$", "p"])

    def test_verifier_refuses_a_fixture_test_that_no_snapshot_shard_runs(self):
        def reports(snapshot_tests):
            ordinary = [dict(package="p", test="TestUnit", action="pass"),
                        dict(package="p", test="TestLiveSchemaX", action="skip", snapshot_fixture_skip=True)]
            data = [dict(suite="ordinary", shards=3, shard=i, complete=True, plan_hash="o", inventory_count=3,
                         selected=[{k: e[k] for k in ("package", "test")}], results=[e])
                    for i, e in enumerate(ordinary + [dict(package="p", test="TestSnapshotA", action="skip",
                                                           snapshot_fixture_skip=True)])]
            data += [dict(suite="snapshot", shards=4, shard=i, complete=True, plan_hash="s", inventory_count=4,
                          selected=[dict(package="p", test=n)], results=[dict(package="p", test=n, action="pass")])
                     for i, n in enumerate(snapshot_tests)]
            return data
        for snapshot_tests, ok in ((["TestSnapshotA", "TestLiveSchemaX", "TestSnapshotB", "TestSnapshotC"], True),
                                   (["TestSnapshotA", "TestSnapshotD", "TestSnapshotB", "TestSnapshotC"], False)):
            with self.subTest(ok=ok), tempfile.TemporaryDirectory() as directory:
                for i, report in enumerate(reports(snapshot_tests)):
                    (Path(directory) / f"ci-{i}.json").write_text(json.dumps(report))
                with redirect_stdout(io.StringIO()):
                    if ok:
                        suites.verify_reports(Path(directory))
                    else:
                        with self.assertRaisesRegex(ValueError, "TestLiveSchemaX"):
                            suites.verify_reports(Path(directory))

    def test_verifier_refuses_missing_duplicate_inconsistent_or_unexecuted_shards(self):
        reports = []
        for suite, count in (("ordinary", 3), ("snapshot", 4)):
            for i in range(count):
                entry = dict(package="p", test=f"Test{i}")
                reports.append(dict(suite=suite, shards=count, shard=i, complete=True,
                                    plan_hash=suite, inventory_count=count, selected=[entry],
                                    results=[dict(entry, action="pass")]))
        mutations = [lambda r: r.pop(), lambda r: r[0].update(shard=1),
                     lambda r: r[0].update(plan_hash="different"),
                     lambda r: r[0].update(complete=False),
                     lambda r: r[0].update(results=[]),
                     lambda r: r[0].update(inventory_count=99)]
        for mutate in [None, *mutations]:
            with self.subTest(mutate=mutate), tempfile.TemporaryDirectory() as directory:
                data = copy.deepcopy(reports)
                if mutate:
                    mutate(data)
                for i, report in enumerate(data):
                    (Path(directory)/f"ci-{i}.json").write_text(json.dumps(report))
                if mutate:
                    with self.assertRaises(ValueError):
                        suites.verify_reports(Path(directory))
                else:
                    suites.verify_reports(Path(directory))

    def run_known(self, events, code, known_text, listing=("TestKnown", "TestOther")):
        """run_shard with --known-failures over one fake package run; returns (code, report)."""
        with tempfile.TemporaryDirectory() as directory:
            known = Path(directory) / "known.txt"
            known.write_text(known_text)
            args = argparse.Namespace(suite="ordinary", shard=0, shards=1, known_failures=known,
                                      report=Path(directory) / "ci-ordinary.json")
            process = unittest.mock.Mock()
            process.stdout = io.StringIO("".join(json.dumps(e) + "\n" for e in events))
            process.wait.return_value = process.poll.return_value = code
            listed = "\n".join(json.dumps(dict(Action="output", Package="p", Output=n + "\n")) for n in listing)
            with patch.dict(os.environ, {"REDIS_URI": "rediss://test:secret@localhost:1"}, clear=True), \
                 patch.object(suites.subprocess, "run", return_value=argparse.Namespace(stdout=listed)), \
                 patch.object(suites.subprocess, "Popen", return_value=process), \
                 patch.object(suites, "TIMINGS") as timings, redirect_stdout(io.StringIO()):
                timings.read_text.return_value = '{"seconds":{"ordinary":{}}}'
                result = suites.run_shard(args)
            text = args.report.read_text()
            self.assertNotIn("secret", text)
            return result, json.loads(text)

    def test_known_failures_pass_a_shard_only_when_they_are_its_exact_leaf_failures(self):
        known = "# comment\nTestKnown/sub cluster ACL gap\n"
        fail_sub = [dict(Action="fail", Test="TestKnown/sub"), dict(Action="pass", Test="TestKnown/ok"),
                    dict(Action="fail", Test="TestKnown")]
        cases = {
            "only the listed leaf fails": (fail_sub + [dict(Action="pass", Test="TestOther")], 1, 0),
            "another test fails too": (fail_sub + [dict(Action="fail", Test="TestOther")], 1, 1),
            "another subtest fails": ([dict(Action="fail", Test="TestKnown/sub"), dict(Action="fail", Test="TestKnown/new"),
                                       dict(Action="fail", Test="TestKnown"), dict(Action="pass", Test="TestOther")], 1, 1),
            "the listed test passes": ([dict(Action="pass", Test="TestKnown/sub"), dict(Action="pass", Test="TestKnown"),
                                        dict(Action="pass", Test="TestOther")], 0, 1),
            "the listed test is skipped": ([dict(Action="skip", Test="TestKnown"), dict(Action="pass", Test="TestOther")], 0, 1),
            "a panic": (fail_sub + [dict(Action="output", Test="TestOther", Output="panic: boom\n"),
                                    dict(Action="fail", Test="TestOther")], 2, 1),
            "a package failure without a failed test": ([dict(Action="pass", Test="TestKnown"),
                                                         dict(Action="pass", Test="TestOther")], 1, 1),
        }
        for name, (events, code, want) in cases.items():
            with self.subTest(name):
                result, report = self.run_known(events, code, known)
                self.assertEqual(result, want)
                self.assertTrue(report["complete"])
                self.assertEqual(report["known_failures"], ["TestKnown/sub"])
        # A listed test that another shard runs is not this shard's to check.
        result, report = self.run_known([dict(Action="pass", Test="TestOther")], 0, known, listing=("TestOther",))
        self.assertEqual((result, report["known_failures"], report["leaf_failures"]), (0, [], []))
        # An empty list (comments only) still checks the shard and admits no failure.
        passing = [dict(Action="pass", Test="TestKnown"), dict(Action="pass", Test="TestOther")]
        result, report = self.run_known(passing, 0, "# no known failures\n")
        self.assertEqual((result, report["known_failures"], report["leaf_failures"], report["panicked"]),
                         (0, [], [], False))
        result, report = self.run_known(fail_sub + [dict(Action="pass", Test="TestOther")], 1, "# no known failures\n")
        self.assertEqual((result, report["leaf_failures"]), (1, [dict(package="p", test="TestKnown/sub")]))
        # An entry without its reason is refused.
        with tempfile.TemporaryDirectory() as directory:
            Path(directory, "bad.txt").write_text("TestNoReason\n")
            with self.assertRaises(SystemExit):
                suites.read_known(Path(directory, "bad.txt"))

    def test_verifier_admits_only_listed_failures_that_fail_wherever_they_run(self):
        known = {"TestKnown/sub": "cluster ACL gap"}

        def reports():
            data = []
            for suite, count in (("ordinary", 3), ("snapshot", 4)):
                for i in range(count):
                    name = "TestKnown" if i == 0 else f"Test{suite}{i}"
                    entry = dict(package="p", test=name)
                    failed = name == "TestKnown"
                    data.append(dict(suite=suite, shards=count, shard=i, complete=True, plan_hash=suite,
                                     inventory_count=count, selected=[entry],
                                     results=[dict(entry, action="fail" if failed else "pass")],
                                     known_failures=["TestKnown/sub"] if failed else [],
                                     leaf_failures=[dict(package="p", test="TestKnown/sub")] if failed else [],
                                     panicked=False))
            return data

        def stale(r):
            r[0].update(results=[dict(package="p", test="TestKnown", action="pass")], leaf_failures=[])
        mutations = {
            "valid": None,
            "no list given": "unlisted",
            "unlisted leaf": lambda r: r[0]["leaf_failures"].append(dict(package="p", test="TestKnown/other")),
            "listed test passed": stale,
            "failure without its leaf": lambda r: r[1]["results"][0].update(action="fail"),
            "unchecked shard": lambda r: r[0].pop("leaf_failures"),
            "panicked shard": lambda r: r[3].update(panicked=True),
            "different list": lambda r: r[0].update(known_failures=[]),
        }
        for name, mutate in mutations.items():
            with self.subTest(name), tempfile.TemporaryDirectory() as directory:
                data = reports()
                if callable(mutate):
                    mutate(data)
                for i, report in enumerate(data):
                    (Path(directory) / f"ci-{i}.json").write_text(json.dumps(report))
                with redirect_stdout(io.StringIO()):
                    if mutate is None:
                        suites.verify_reports(Path(directory), known)
                    else:
                        with self.assertRaises(ValueError):
                            suites.verify_reports(Path(directory), None if mutate == "unlisted" else known)
        # A listed test that no shard runs must be pruned.
        with tempfile.TemporaryDirectory() as directory:
            for i, report in enumerate(reports()):
                (Path(directory) / f"ci-{i}.json").write_text(json.dumps(report))
            with redirect_stdout(io.StringIO()), self.assertRaisesRegex(ValueError, "TestGone"):
                suites.verify_reports(Path(directory), dict(known, TestGone="fixed"))
        # With an empty list, checked reports that all passed verify, and any failure is refused.
        for failing in (False, True):
            with self.subTest(empty_list_failing=failing), tempfile.TemporaryDirectory() as directory:
                data = reports()
                for report in data:
                    report.update(known_failures=[], leaf_failures=[],
                                  results=[dict(r, action="pass") for r in report["results"]])
                if failing:
                    data[0].update(results=[dict(package="p", test="TestKnown", action="fail")],
                                   leaf_failures=[dict(package="p", test="TestKnown/sub")])
                for i, report in enumerate(data):
                    (Path(directory) / f"ci-{i}.json").write_text(json.dumps(report))
                with redirect_stdout(io.StringIO()):
                    if failing:
                        with self.assertRaises(ValueError):
                            suites.verify_reports(Path(directory), {})
                    else:
                        suites.verify_reports(Path(directory), {})

    def test_cluster_api_known_failures_list_is_well_formed(self):
        known = suites.read_known(Path(__file__).with_name("cluster_api_known_failures.txt"))
        self.assertTrue(all(name.startswith("Test") and reason for name, reason in known.items()))

    def test_timings_keep_each_suites_slowest_architecture_and_refuse_incomplete_runs(self):
        def report_set(directory, seconds):
            directory.mkdir()
            for suite, count in (("ordinary", 3), ("snapshot", 4)):
                for i in range(count):
                    entry = dict(package="p", test=f"Test{i}")
                    report = dict(suite=suite, shards=count, shard=i, complete=True, plan_hash=suite,
                                  inventory_count=count, selected=[entry],
                                  results=[dict(entry, action="pass", seconds=seconds[suite][i])])
                    # The layout actions/download-artifact gives one artifact per directory.
                    path = directory / f"go-tests-{suite}-{i}" / f"ci-{suite}.json"
                    path.parent.mkdir()
                    path.write_text(json.dumps(report))
        with tempfile.TemporaryDirectory() as root:
            amd, arm, output = Path(root, "amd64"), Path(root, "arm64"), Path(root, "timings.json")
            report_set(amd, {"snapshot": [12.344, 0.99, 3.0, 1.0], "ordinary": [2.5, 0.2, 7.0]})
            report_set(arm, {"snapshot": [11.0, 0.98, 4.256, 1.0], "ordinary": [2.75, 0.3, 6.0]})
            argv = ["ci_go_suites.py", "timings", "--reports", str(amd), str(arm),
                    "--source-run", "run", "--description", "d", "--output", str(output)]
            with patch("sys.argv", argv), redirect_stdout(io.StringIO()):
                self.assertEqual(suites.main(), 0)
            self.assertEqual(json.loads(output.read_text()), {
                "source_run": "run", "description": "d",
                "seconds": {"snapshot": {"Test0": 12.34, "Test2": 4.26, "Test3": 1.0},
                            "ordinary": {"Test0": 2.75, "Test2": 7.0}}})
            # A failed or incomplete architecture can't become the source.
            failed = next(arm.rglob("ci-snapshot.json"))
            failed.write_text(json.dumps(dict(json.loads(failed.read_text()), complete=False)))
            with redirect_stdout(io.StringIO()), self.assertRaises(ValueError):
                suites.collect_timings([amd, arm])


if __name__ == "__main__":
    unittest.main()
