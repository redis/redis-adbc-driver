"""Setup provenance (#754): the source's real scale factor and the Redis library actually loaded.

Synthetic engines only, no Redis, DuckDB or generated data. The library path
comes from the repository's real adbc_driver_redis._driver_path, so the
REDIS_ADBC_LIBRARY override is the package's own resolution.
"""

import argparse
from contextlib import redirect_stdout
from decimal import Decimal
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import patch

import isolation
import run


HERE = Path(__file__).resolve().parent
PACKAGE = HERE.parents[1] / "python" / "adbc_driver_redis" / "__init__.py"
# TPC-H at SF 0.1, as the 2026-11-26 Flex run loaded it: 1,000 suppliers.
SF01_TPCH = {"nation": 25, "region": 5, "supplier": 1_000, "customer": 15_000}
INFO = {"vendor_name": "Redis", "vendor_version": "8.8.0", "vendor_arrow_version": None,
        "driver_name": "ADBC Driver Foundry Driver for Redis", "driver_version": "v0.1.0",
        "driver_arrow_version": "v18.9.0", "driver_adbc_version": 1_001_000}


class Source:
    """The setup phase's DuckDB source: table -> row count."""

    def __init__(self, counts):
        self.counts, self.sql = counts, None

    def execute(self, sql):
        self.sql = sql
        return self

    def fetchall(self):
        if self.sql == "SHOW TABLES":
            return [(table,) for table in self.counts]
        return [(self.counts[self.sql.split('"')[1]],)]

    def close(self):
        pass


class Redis:
    """The loaded fixture: the same counts, and the driver's GetInfo answer."""

    def __init__(self, counts, info=INFO):
        self.counts, self.info, self.closed, self.sql = counts, info, False, None

    def cursor(self):
        return self

    def __enter__(self):
        return self

    def __exit__(self, *args):
        pass

    def execute(self, sql):
        self.sql = sql

    def fetchone(self):
        return (self.counts[self.sql.split('"')[1]],)

    def adbc_get_info(self):
        if isinstance(self.info, Exception):
            raise self.info
        return self.info

    def close(self):
        self.closed = True


def real_package(dbapi):
    """The repository's adbc_driver_redis package (its real _driver_path) with a synthetic dbapi."""
    spec = importlib.util.spec_from_file_location("adbc_driver_redis", PACKAGE)
    package = importlib.util.module_from_spec(spec)
    with patch.dict(sys.modules, {"adbc_driver_manager": types.ModuleType("adbc_driver_manager")}):
        spec.loader.exec_module(package)
    package.dbapi = dbapi
    return package


class ProvenanceTests(unittest.TestCase):
    def private(self, root):
        private = root / "private"
        private.mkdir()
        (private / "connection.json").write_text(json.dumps({
            "uri": "rediss://test:private-secret@localhost:12000/0",
            "db_kwargs": {"adbc.redis.flex": "false"}}))
        (private / "server.json").write_text(json.dumps({"search_on_bigstore": False}))
        # A source build loaded through REDIS_ADBC_LIBRARY, outside the private profile.
        library = root / "build" / "libadbc_driver_redis.so"
        library.parent.mkdir()
        library.write_bytes(b"synthetic driver built from a branch; never loaded")
        return private, library

    def setup(self, root, argv, counts, redis=None):
        private, library = self.private(root)
        args = run_args(["tpch", "--private", str(private), "--output", str(root / "results"),
                         "--load-only", "--reuse-loaded", *argv])
        redis = redis or Redis(counts)
        connected = []
        dbapi = types.SimpleNamespace(connect=lambda *a, **k: connected.append(a) or redis)
        modules = {"adbc_driver_redis": real_package(dbapi)}
        with patch.dict(sys.modules, modules), patch.dict(os.environ, {"REDIS_ADBC_LIBRARY": str(library)}), \
                patch.object(run, "prepare", return_value=(Source(counts), [("1", "")])) as prepared, \
                patch.object(run.importlib.metadata, "version", return_value="0.0.31"), \
                patch.object(isolation, "cgroup_limit", return_value=None), redirect_stdout(io.StringIO()):
            try:
                run.setup(args)
            finally:
                folder = args.output / "tpch"
        self.assertEqual(prepared.call_args.args[3], args.scale_factor)
        return folder, library, redis, connected

    def test_default_sf01_load_with_library_override_records_scale_and_library(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder, library, redis, _ = self.setup(Path(tmp), [], SF01_TPCH)
            text = (folder / "metadata.json").read_text()
            metadata = json.loads(text)
            self.assertEqual(metadata["scale_factor"], 0.1)
            self.assertEqual(metadata["scale_factor_check"],
                             {"table": "supplier", "source_rows": 1_000, "expected_rows": 1_000})
            self.assertEqual(metadata["driver_library"], {
                "file": "libadbc_driver_redis.so", "source": "REDIS_ADBC_LIBRARY",
                "sha256": hashlib.sha256(library.read_bytes()).hexdigest()})
            # The wheel's version stays, under a name that says what it is.
            self.assertEqual(metadata["driver_package"], "0.0.31")
            self.assertNotIn("driver", metadata)
            self.assertEqual(metadata["driver_info"], {k: v for k, v in INFO.items() if v is not None})
            self.assertNotIn(str(library.parent), text)
            self.assertNotIn("private-secret", text)
            prepared = [json.loads(l) for l in (folder / "events.jsonl").read_text().splitlines()][0]
            self.assertEqual(prepared["scale_factor"], 0.1)
            self.assertTrue(redis.closed)

    def test_sf01_source_with_explicit_sf1_is_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaisesRegex(ValueError, "supplier has 1000 rows, but scale factor 1 has 10000"):
                self.setup(Path(tmp), ["--scale-factor", "1"], SF01_TPCH)
            folder = Path(tmp) / "results" / "tpch"
            self.assertFalse((folder / "metadata.json").exists())
            events = [json.loads(l) for l in (folder / "events.jsonl").read_text().splitlines()]
            self.assertEqual([e["event"] for e in events], ["suite_error"])

    def test_get_info_failure_is_recorded_and_the_connection_closed(self):
        with tempfile.TemporaryDirectory() as tmp:
            redis = Redis(SF01_TPCH, info=RuntimeError("GetInfo refused at rediss://u:pw@10.0.0.1:12000"))
            folder, _, _, _ = self.setup(Path(tmp), ["--scale-factor", "0.1"], SF01_TPCH, redis)
            info = json.loads((folder / "metadata.json").read_text())["driver_info"]
            self.assertEqual(info, {"error": "GetInfo refused at [redacted URI]"})
            self.assertTrue(redis.closed)

    def test_scale_rules_match_measured_counts_and_refuse_unverified_scales(self):
        measured = {("tpch", "0.1"): ("supplier", 1_000), ("tpch", "1"): ("supplier", 10_000),
                    ("ssb", "0.1"): ("supplier", 200), ("ssb", "1"): ("supplier", 2_000),
                    ("tpcds", "0.1"): ("customer", 10_000), ("tpcds", "1"): ("customer", 100_000),
                    ("tpcds", "10"): ("customer", 500_000), ("tpch", "100"): ("supplier", 1_000_000)}
        for (suite, sf), expected in measured.items():
            with self.subTest(suite=suite, sf=sf):
                self.assertEqual(run.expected_scale_rows(suite, run.scale_factor(sf)), expected)
        with self.assertRaisesRegex(ValueError, "no verified TPC-DS customer row count for scale factor 2"):
            run.expected_scale_rows("tpcds", run.scale_factor("2"))
        with self.assertRaisesRegex(ValueError, "fractional supplier row count"):
            run.expected_scale_rows("tpch", run.scale_factor("0.00001"))
        for invalid in ("0", "-1", "nan", "inf", "one"):
            with self.subTest(invalid=invalid), self.assertRaises(argparse.ArgumentTypeError):
                run.scale_factor(invalid)
        self.assertEqual(run.scale_label(run.scale_factor("1.0")), "1")
        self.assertEqual(run.scale_label(run.scale_factor("10")), "10")
        self.assertEqual(run.source_path(Path("p"), "tpch", run.scale_factor("0.10")), Path("p/tpch-sf0.1.duckdb"))
        self.assertEqual(run.source_path(Path("p"), "tpch"), Path("p/tpch-sf0.1.duckdb"))

    def test_preparation_generates_the_requested_scale_into_its_own_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            private, executed, opened = Path(tmp), [], []

            class Generator(Source):
                def execute(self, sql):
                    executed.append(sql)
                    return super().execute(sql)

                def fetchall(self):
                    if self.sql == "SHOW TABLES" and not any(s.startswith("CALL") for s in executed):
                        return []
                    if "tpch_queries()" in self.sql:
                        return [(1, "SELECT 1")]
                    return super().fetchall()

            duckdb = types.SimpleNamespace(connect=lambda path: opened.append(path) or Generator(SF01_TPCH))
            with patch.dict(sys.modules, {"duckdb": duckdb}):
                c, queries = run.prepare("tpch", private, private / "queries", run.scale_factor("0.1"))
            self.assertEqual(opened, [str(private / "tpch-sf0.1.duckdb")])
            self.assertIn("CALL dbgen(sf=0.1)", executed)
            self.assertEqual(run.check_scale_factor(c, "tpch", run.scale_factor("0.1"))["source_rows"], 1_000)

    def test_both_redis_routes_record_the_loaded_library_per_query(self):
        with tempfile.TemporaryDirectory() as tmp:
            private, library = self.private(Path(tmp))
            digest = hashlib.sha256(library.read_bytes()).hexdigest()
            redis = Redis(SF01_TPCH)
            conn = unittest.mock.Mock()
            conn.execute.return_value = conn
            conn.fetchone.return_value = ("synthetic-extension",)
            modules = {"adbc_driver_redis": real_package(types.SimpleNamespace(connect=lambda *a, **k: redis)),
                       "duckdb": types.SimpleNamespace(connect=unittest.mock.Mock(return_value=conn))}
            with patch.dict(sys.modules, modules), patch.dict(os.environ, {"REDIS_ADBC_LIBRARY": str(library)}):
                _, direct = isolation.connect_engine(argparse.Namespace(private=private, suite="tpch", engine="redis"))
                _, attached = isolation.connect_engine(argparse.Namespace(private=private, suite="tpch",
                                                                          engine="duckdb_adbc"))
                isolation.connect_engine(argparse.Namespace(private=private, suite="tpch", engine="duckdb",
                                                            scale_factor=run.scale_factor("0.1")))
            loaded = {"file": "libadbc_driver_redis.so", "sha256": digest, "source": "REDIS_ADBC_LIBRARY"}
            self.assertEqual(direct["redis_library"], loaded)
            self.assertEqual(direct["driver_info"]["driver_version"], "v0.1.0")
            self.assertEqual(attached["redis_library"], loaded)
            self.assertEqual(attached["redis_library_sha256"], digest)
            modules["duckdb"].connect.assert_called_with(str(private / "tpch-sf0.1.duckdb"), read_only=True)
            for provenance in (direct, attached):
                self.assertNotIn(str(library.parent), json.dumps(provenance))

    def test_workers_and_supervisor_pass_the_scale_factor_on(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "tpch").mkdir()
            commands = []
            args = argparse.Namespace(private=root, output=root, suite="tpch", query="1", duckdb_only=True,
                                      include_duckdb_adbc=False, scale_factor=run.scale_factor("0.1"))
            with redirect_stdout(io.StringIO()):
                isolation.run_query(args, runner=lambda cmd, **kw: commands.append(cmd)
                                    or subprocess.CompletedProcess(cmd, 1))
            self.assertTrue(commands)
            for cmd in commands:
                self.assertEqual(cmd[cmd.index("--scale-factor") + 1], "0.1")
                self.assertEqual(run_args(cmd[3:]).scale_factor, Decimal("0.1"))

            harness = root / "harness"
            harness.mkdir()
            (harness / "supervise.py").write_text((HERE / "supervise.py").read_text())
            (harness / "run.py").write_text(
                "import json, sys\nfrom pathlib import Path\n"
                "with Path(sys.argv[sys.argv.index('--output') + 1], 'argv.json').open('a') as out:\n"
                "    out.write(json.dumps(sys.argv[1:]) + '\\n')\n")
            output = root / "results"
            (output / "tpch").mkdir(parents=True)
            for extra, expected in ((["--scale-factor", "0.1"], ["--scale-factor", "0.1"]), ([], [])):
                (output / "argv.json").unlink(missing_ok=True)
                subprocess.run([sys.executable, str(harness / "supervise.py"), "tpch", "--output", str(output),
                                "--private", str(root), *extra], check=True, capture_output=True, timeout=60)
                loading = json.loads((output / "argv.json").read_text().splitlines()[0])
                self.assertIn("--load-only", loading)
                self.assertEqual([a for a in loading if a in ("--scale-factor", "0.1")], expected)


def run_args(argv):
    with patch.object(sys, "argv", ["run.py", *argv]):
        return run.parse_args()


if __name__ == "__main__":
    unittest.main()
