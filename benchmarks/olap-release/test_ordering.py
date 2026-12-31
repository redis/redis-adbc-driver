"""Unit tests for top-level ORDER BY / LIMIT validation across in-memory and disk-backed paths."""

import argparse
from decimal import Decimal
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import isolation
import ordering
import run


def _validate_both(actual, expected, *, sql=None, columns=None, order=None,
                   null_order="postgres", boundary_peers=None, chunk_size=4096):
    """Run both in-memory (run.equal / ordering.validate_rows) and disk-backed
    (isolation.validate_files) validation and return (mem_ok, disk_ok, mem_exc, disk_exc, mem_receipt, disk_receipt)."""
    mem_exc = None
    mem_receipt = None
    try:
        mem_receipt = ordering.validate_rows(
            actual, expected, sql=sql, columns=columns, order=order,
            null_order=null_order, boundary_peers=boundary_peers,
        )
        mem_ok = True
    except Exception as exc:
        mem_exc = exc
        mem_ok = False

    eq_ok = run.equal(
        actual, expected, sql=sql, columns=columns, order=order,
        null_order=null_order, boundary_peers=boundary_peers,
    )
    assert eq_ok == mem_ok, f"run.equal ({eq_ok}) disagreed with validate_rows ({mem_ok})"

    disk_exc = None
    disk_receipt = {}
    width = len(expected[0]) if expected else (len(actual[0]) if actual else 1)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        isolation.dump_rows(root / "ref.pickle", width, expected)
        isolation.dump_rows(root / "act.pickle", width, actual)
        try:
            isolation.validate_files(
                root / "ref.pickle",
                root / "act.pickle",
                root,
                sql=sql,
                columns=columns,
                order=order,
                null_order=null_order,
                boundary_peers=boundary_peers,
                receipt=disk_receipt,
                chunk_size=chunk_size,
            )
            disk_ok = True
        except Exception as exc:
            disk_exc = exc
            disk_ok = False
    return mem_ok, disk_ok, mem_exc, disk_exc, mem_receipt, disk_receipt


class UnorderedMultisetTests(unittest.TestCase):
    def test_default_without_sql_preserves_multiset(self):
        mem_ok, disk_ok, _, _, mem_r, disk_r = _validate_both([(2,), (1,)], [(1,), (2,)])
        self.assertTrue(mem_ok)
        self.assertTrue(disk_ok)
        self.assertEqual(mem_r, {"mode": "multiset"})
        self.assertEqual(disk_r, {"mode": "multiset"})

    def test_no_top_level_order_by_preserves_multiset(self):
        queries = [
            "SELECT x, y FROM t",
            "WITH cte AS (SELECT x, y FROM t ORDER BY x ASC) SELECT x, y FROM cte",
            "SELECT x, y FROM (SELECT x, y FROM t ORDER BY x DESC) sub",
            "SELECT x, rank() OVER (ORDER BY x DESC) AS rk FROM t",
            "SELECT x, y FROM t LIMIT 10",
        ]
        for sql in queries:
            with self.subTest(sql=sql):
                mem_ok, disk_ok, _, _, mem_r, disk_r = _validate_both(
                    [(2, "b"), (1, "a")], [(1, "a"), (2, "b")], sql=sql,
                )
                self.assertTrue(mem_ok)
                self.assertTrue(disk_ok)
                self.assertEqual(mem_r["mode"], "multiset")
                self.assertFalse(mem_r["has_order_by"])
                self.assertEqual(mem_r, disk_r)

    def test_unordered_still_rejects_missing_duplicate_or_changed_rows(self):
        sql = "SELECT x, y FROM t"
        expected = [(1, "a"), (1, "b"), (2, "c")]
        for bad in (
            [(1, "a"), (2, "c")],              # missing row
            [(1, "a"), (1, "a"), (2, "c")],    # duplicated row replacing peer
            [(1, "a"), (1, "x"), (2, "c")],    # changed value
        ):
            with self.subTest(bad=bad):
                mem_ok, disk_ok, _, _, _, _ = _validate_both(bad, expected, sql=sql)
                self.assertFalse(mem_ok)
                self.assertFalse(disk_ok)


class OrderedNegativeAndPositiveTests(unittest.TestCase):
    def test_issue_1055_reproducer_rejects_reversed_distinct_keys(self):
        sql = "SELECT x FROM t ORDER BY x ASC"
        mem_ok, disk_ok, mem_exc, disk_exc, _, _ = _validate_both(
            [(2,), (1,)], [(1,), (2,)], sql=sql,
        )
        self.assertFalse(mem_ok)
        self.assertFalse(disk_ok)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(
            [(1,), (2,)], [(1,), (2,)], sql=sql,
        )
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(mem_r["mode"], "ordered_peers")
        self.assertEqual(mem_r, disk_r)

    def test_rejects_reversed_desc_interleaved_and_secondary_keys(self):
        cases = [
            ("SELECT x FROM t ORDER BY x DESC", [(1,), (2,)], [(2,), (1,)]),
            ("SELECT x FROM t ORDER BY x ASC", [(1,), (2,), (1,)], [(1,), (1,), (2,)]),
            ("SELECT a, b FROM t ORDER BY a ASC, b DESC",
             [(1, 1), (1, 2), (2, 5)], [(1, 2), (1, 1), (2, 5)]),
            ("SELECT a, b FROM t ORDER BY 2 DESC, 1 ASC",
             [(1, 10), (2, 20)], [(2, 20), (1, 10)]),
        ]
        for sql, actual, expected in cases:
            with self.subTest(sql=sql):
                mem_ok, disk_ok, mem_exc, disk_exc, _, _ = _validate_both(actual, expected, sql=sql)
                self.assertFalse(mem_ok)
                self.assertFalse(disk_ok)
                self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
                self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_alias_shadows_input_column_in_order_by(self):
        # SQL standard: ORDER BY a refers to output alias `b AS a` (col 0), not `a AS b` (col 1).
        sql = "SELECT b AS a, a AS b FROM t ORDER BY a ASC"
        expected = [(1, 20), (2, 10)]
        self.assertTrue(_validate_both([(1, 20), (2, 10)], expected, sql=sql)[0])
        mem_ok, disk_ok, mem_exc, disk_exc, _, _ = _validate_both([(2, 10), (1, 20)], expected, sql=sql)
        self.assertFalse(mem_ok)
        self.assertFalse(disk_ok)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_null_placement_explicit_and_engine_defaults(self):
        # (sql, null_order, valid_rows, wrong_null_rows)
        cases = [
            ("SELECT x FROM t ORDER BY x ASC", "postgres", [(1,), (2,), (None,)], [(None,), (1,), (2,)]),
            ("SELECT x FROM t ORDER BY x ASC", "duckdb", [(1,), (2,), (None,)], [(None,), (1,), (2,)]),
            ("SELECT x FROM t ORDER BY x ASC NULLS FIRST", "postgres", [(None,), (1,), (2,)], [(1,), (2,), (None,)]),
            ("SELECT x FROM t ORDER BY x ASC NULLS LAST", "postgres", [(1,), (2,), (None,)], [(None,), (1,), (2,)]),
            ("SELECT x FROM t ORDER BY x DESC", "postgres", [(None,), (2,), (1,)], [(2,), (1,), (None,)]),
            ("SELECT x FROM t ORDER BY x DESC", "duckdb", [(2,), (1,), (None,)], [(None,), (2,), (1,)]),
            ("SELECT x FROM t ORDER BY x DESC NULLS FIRST", "duckdb", [(None,), (2,), (1,)], [(2,), (1,), (None,)]),
            ("SELECT x FROM t ORDER BY x DESC NULLS LAST", "postgres", [(2,), (1,), (None,)], [(None,), (2,), (1,)]),
            ("SELECT a, b FROM t ORDER BY a ASC, b ASC NULLS FIRST", "postgres",
             [(1, None), (1, 10), (2, None)], [(1, 10), (1, None), (2, None)]),
        ]
        for sql, null_order, valid, wrong in cases:
            with self.subTest(sql=sql, null_order=null_order):
                ok_m, ok_d, _, _, _, _ = _validate_both(valid, valid, sql=sql, null_order=null_order)
                self.assertTrue(ok_m)
                self.assertTrue(ok_d)
                bad_m, bad_d, mem_exc, disk_exc, _, _ = _validate_both(wrong, valid, sql=sql, null_order=null_order)
                self.assertFalse(bad_m)
                self.assertFalse(bad_d)
                self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
                self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_cross_engine_desc_default_null_order_against_duckdb_reference(self):
        # DuckDB puts NULLs last for `ORDER BY x DESC`; Redis/PostgreSQL puts NULLs first.
        sql = "SELECT x, y FROM t ORDER BY x DESC"
        duckdb_ref = [(2, "b"), (1, "a"), (None, "n")]
        redis_valid = [(None, "n"), (2, "b"), (1, "a")]
        ok_m, ok_d, _, _, _, _ = _validate_both(redis_valid, duckdb_ref, sql=sql, null_order="postgres")
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        # If Redis puts NULL last on `ORDER BY x DESC`, Redis violated PostgreSQL NULL ordering.
        bad_m, bad_d, _, _, _, _ = _validate_both(duckdb_ref, duckdb_ref, sql=sql, null_order="postgres")
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)

    def test_positive_reordered_peers_and_null_peers_both_paths(self):
        sql = "SELECT k, v FROM t ORDER BY k ASC NULLS FIRST"
        expected = [(None, "a"), (None, "b"), (1, "x"), (1, "y"), (2, "z")]
        reordered_peers = [(None, "b"), (None, "a"), (1, "y"), (1, "x"), (2, "z")]
        mem_ok, disk_ok, _, _, mem_r, disk_r = _validate_both(
            reordered_peers, expected, sql=sql, chunk_size=2,
        )
        self.assertTrue(mem_ok)
        self.assertTrue(disk_ok)
        self.assertEqual(mem_r["mode"], "ordered_peers")
        self.assertEqual(disk_r["mode"], "ordered_peers")

    def test_negative_missing_duplicated_and_changed_rows_in_ordered_result(self):
        sql = "SELECT k, v FROM t ORDER BY k ASC"
        expected = [(1, "a"), (1, "b"), (2, "c"), (3, "d")]
        cases = [
            [(1, "a"), (2, "c"), (3, "d")],                  # missing row
            [(1, "a"), (1, "a"), (2, "c"), (3, "d")],        # duplicated peer replacing another
            [(1, "a"), (1, "b"), (2, "c"), (3, "d"), (3, "d")],  # extra duplicate
            [(1, "a"), (1, "WRONG"), (2, "c"), (3, "d")],    # changed non-sort column
            [(1, "a"), (1, "b"), (2, "c"), (4, "d")],        # changed sort key
        ]
        for bad in cases:
            with self.subTest(bad=bad):
                mem_ok, disk_ok, _, _, _, _ = _validate_both(bad, expected, sql=sql, chunk_size=2)
                self.assertFalse(mem_ok)
                self.assertFalse(disk_ok)

    def test_disk_backed_catches_misordering_across_chunk_boundary(self):
        sql = "SELECT k, v FROM t ORDER BY k ASC"
        expected = [(i, f"row-{i}") for i in range(20)]
        # Swap rows 3 and 4, straddling chunk_size=4 boundary.
        swapped = list(expected)
        swapped[3], swapped[4] = swapped[4], swapped[3]
        mem_ok, disk_ok, mem_exc, disk_exc, _, _ = _validate_both(
            swapped, expected, sql=sql, chunk_size=4,
        )
        self.assertFalse(mem_ok)
        self.assertFalse(disk_ok)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_small_distinct_numeric_column_values_and_expression_drift(self):
        # Strictly ascending distinct values within 1e-6 allow secondary key to decrease.
        sql_col = "SELECT a, b FROM t ORDER BY a ASC, b ASC"
        valid = [(Decimal("1.0000000"), 10), (Decimal("1.0000004"), 5)]
        self.assertTrue(_validate_both(valid, valid, sql=sql_col)[0])
        # Reversed distinct column values must still fail.
        reversed_col = [(Decimal("1.0000004"), 5), (Decimal("1.0000000"), 10)]
        mem_ok, disk_ok, _, _, _, _ = _validate_both(reversed_col, valid, sql=sql_col)
        self.assertFalse(mem_ok)
        self.assertFalse(disk_ok)

        # Transitive FP drift attack on an expression key must be rejected.
        sql_expr = "SELECT a, b FROM t ORDER BY a - b ASC"
        drift = [
            (Decimal("2.0000000"), Decimal("1.0")),
            (Decimal("1.9999995"), Decimal("1.0")),
            (Decimal("1.9999990"), Decimal("1.0")),
            (Decimal("1.9999985"), Decimal("1.0")),
        ]
        ordered = list(reversed(drift))
        mem_ok, disk_ok, mem_exc, disk_exc, _, _ = _validate_both(drift, ordered, sql=sql_expr)
        self.assertFalse(mem_ok)
        self.assertFalse(disk_ok)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)


class ProjectedAndUnprojectedExpressionTests(unittest.TestCase):
    def test_projected_arithmetic_expression(self):
        sql = (
            "WITH v2 AS (SELECT name, sum_sales, avg_monthly_sales FROM src) "
            "SELECT * FROM v2 ORDER BY sum_sales - avg_monthly_sales ASC, 1 ASC"
        )
        expected = [("a", 10, 8), ("b", 15, 10), ("c", 20, 10)]  # diffs: 2, 5, 10
        reversed_rows = [("b", 15, 10), ("a", 10, 8), ("c", 20, 10)]
        ok_m, ok_d, _, _, receipt, _ = _validate_both(expected, expected, sql=sql)
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(receipt["mode"], "ordered_peers")
        bad_m, bad_d, mem_exc, disk_exc, _, _ = _validate_both(reversed_rows, expected, sql=sql)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_projected_case_and_select_subexpression_substitution(self):
        # Mirrors TPC-DS Q70/Q86 pattern.
        sql = (
            "SELECT sum(v) AS total_sum, s_state, s_county, "
            "grouping(s_state)+grouping(s_county) AS lochierarchy, "
            "rank() OVER (ORDER BY sum(v) DESC) AS rank_within_parent "
            "FROM t GROUP BY ROLLUP(s_state, s_county) "
            "ORDER BY lochierarchy DESC NULLS FIRST, "
            "CASE WHEN grouping(s_state)+grouping(s_county) = 0 THEN s_state END NULLS FIRST, "
            "rank_within_parent NULLS FIRST"
        )
        expected = [
            (100, None, None, 2, 1),
            (60, "CA", None, 1, 1),
            (40, "NY", None, 1, 2),
            (30, "CA", "Alameda", 0, 1),
            (20, "NY", "Kings", 0, 1),
        ]
        self.assertTrue(_validate_both(expected, expected, sql=sql)[0])
        # Swap CA and NY at lochierarchy=0 (violates CASE key).
        wrong = list(expected)
        wrong[3], wrong[4] = wrong[4], wrong[3]
        bad_m, bad_d, mem_exc, disk_exc, _, _ = _validate_both(wrong, expected, sql=sql)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_select_star_with_runtime_columns(self):
        sql = "SELECT * FROM external_table ORDER BY y DESC, x ASC"
        expected = [(1, 20), (2, 10)]
        ok_m, ok_d, _, _, receipt, _ = _validate_both(expected, expected, sql=sql, columns=["x", "y"])
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(receipt["mode"], "ordered_peers")
        bad_m, bad_d, _, _, _, _ = _validate_both([(2, 10), (1, 20)], expected, sql=sql, columns=["x", "y"])
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)

    def test_trailing_unprojected_sort_key_validates_prefix_and_records_scope(self):
        sql = "SELECT a, b FROM t ORDER BY a ASC, hidden_id DESC"
        expected = [(1, "first"), (1, "second"), (2, "third")]
        # Reordered within equal projected prefix a=1: accepted (hidden_id is unprojected).
        reordered_within_prefix = [(1, "second"), (1, "first"), (2, "third")]
        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(reordered_within_prefix, expected, sql=sql)
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(mem_r, {
            "mode": "ordered_prefix_peers",
            "has_order_by": True,
            "total_order_keys": 2,
            "resolved_order_keys": 1,
            "unprojected_order_keys": 1,
            "null_order": "postgres",
        })
        self.assertEqual(mem_r, disk_r)
        # Reversed projected prefix key a: STILL REJECTED!
        reversed_prefix = [(2, "third"), (1, "first"), (1, "second")]
        bad_m, bad_d, mem_exc, disk_exc, _, _ = _validate_both(reversed_prefix, expected, sql=sql)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)
        self.assertIsInstance(mem_exc, ordering.OrderMismatchError)
        self.assertIsInstance(disk_exc, ordering.OrderMismatchError)

    def test_leading_unprojected_sort_key_falls_back_explicitly_to_multiset(self):
        sql = "SELECT a, b FROM t ORDER BY hidden_id ASC, a ASC"
        expected = [(1, "x"), (2, "y")]
        reversed_a = [(2, "y"), (1, "x")]
        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(reversed_a, expected, sql=sql)
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(mem_r, {
            "mode": "multiset",
            "has_order_by": True,
            "total_order_keys": 2,
            "resolved_order_keys": 0,
            "unprojected_order_keys": 2,
            "reason": "unprojected_leading_order_key",
        })
        self.assertEqual(mem_r, disk_r)


class LimitTieHandlingTests(unittest.TestCase):
    def test_limit_not_reached_and_limit_exceeded(self):
        sql = "SELECT x, y FROM t ORDER BY x ASC LIMIT 5"
        expected = [(1, "a"), (2, "b")]
        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(expected, expected, sql=sql)
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertEqual(mem_r["limit"], 5)
        self.assertFalse(mem_r["limit_reached"])
        self.assertEqual(mem_r["limit_tie_handling"], "not_reached")
        self.assertEqual(mem_r, disk_r)

        too_many = [(i, str(i)) for i in range(6)]
        bad_m, bad_d, _, _, _, _ = _validate_both(too_many, too_many, sql=sql)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)

    def test_limit_reached_exact_boundary_and_boundary_mismatch_diagnosis(self):
        sql = "SELECT x, y FROM t ORDER BY x ASC LIMIT 3"
        expected = [(1, "a"), (2, "b"), (2, "c")]
        # Reordered peers with identical boundary multiset pass.
        reordered = [(1, "a"), (2, "c"), (2, "b")]
        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(reordered, expected, sql=sql)
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertTrue(mem_r["limit_reached"])
        self.assertEqual(mem_r["limit_tie_handling"], "exact_boundary_match")
        self.assertEqual(mem_r, disk_r)

        # Different boundary tie row without boundary_peers MUST fail with explicit diagnosis.
        alt_tie = [(1, "a"), (2, "d"), (2, "b")]
        bad_m, bad_d, mem_exc, disk_exc, _, _ = _validate_both(alt_tie, expected, sql=sql)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)
        self.assertIsInstance(mem_exc, ordering.LimitBoundaryMismatchError)
        self.assertIsInstance(disk_exc, ordering.LimitBoundaryMismatchError)

    def test_limit_reached_with_boundary_tie_pool_accepts_valid_ties_and_rejects_bad_rows(self):
        sql = "SELECT x, y FROM t ORDER BY x ASC LIMIT 3"
        expected = [(1, "a"), (2, "b"), (2, "c")]
        pool = [(2, "b"), (2, "c"), (2, "d")]

        # Valid alternate tie selection from pool passes in both memory and disk validators.
        alt_tie = [(1, "a"), (2, "d"), (2, "b")]
        ok_m, ok_d, _, _, mem_r, disk_r = _validate_both(
            alt_tie, expected, sql=sql, boundary_peers=pool, chunk_size=2,
        )
        self.assertTrue(ok_m)
        self.assertTrue(ok_d)
        self.assertTrue(mem_r["limit_reached"])
        self.assertEqual(mem_r["limit_tie_handling"], "boundary_tie_pool")
        self.assertEqual(mem_r, disk_r)

        # Hallucinated/changed row at boundary fails even with boundary_peers.
        bad_tie = [(1, "a"), (2, "HALLUCINATED"), (2, "b")]
        bad_m, bad_d, _, _, _, _ = _validate_both(bad_tie, expected, sql=sql, boundary_peers=pool)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)

        # Over-duplicated boundary row fails even though (2, "b") is in pool once.
        dup_tie = [(1, "a"), (2, "b"), (2, "b")]
        bad_m, bad_d, _, _, _, _ = _validate_both(dup_tie, expected, sql=sql, boundary_peers=pool)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)

        # Strict-prefix mismatch fails even when boundary rows are in pool.
        bad_prefix = [(1, "WRONG"), (2, "d"), (2, "b")]
        bad_m, bad_d, _, _, _, _ = _validate_both(bad_prefix, expected, sql=sql, boundary_peers=pool)
        self.assertFalse(bad_m)
        self.assertFalse(bad_d)


class WorkerReceiptAndCorpusTests(unittest.TestCase):
    def _run_worker(self, sql, engine, ref_rows, act_rows, columns=None):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            output = root / "out"
            qdir = output / "tpch" / "queries"
            qdir.mkdir(parents=True)
            (qdir / "1.sql").write_text(sql)
            artifacts = root / "artifacts"
            scratch = root / "scratch"
            artifacts.mkdir()
            scratch.mkdir()
            width = len(ref_rows[0]) if ref_rows else 1
            for name, rows in (("duckdb", ref_rows), (engine, act_rows)):
                status = {
                    "artifacts": {
                        str(repeat): isolation.dump_rows(artifacts / f"{name}-{repeat}.pickle", width, rows)
                        for repeat in range(4)
                    }
                }
                if columns is not None and name == "duckdb":
                    status["column_names"] = list(columns)
                (artifacts / f"{name}.json").write_text(json.dumps(status))
            args = argparse.Namespace(
                output=output, suite="tpch", query="1", engine=engine,
                artifacts=artifacts, scratch=scratch,
            )
            code = isolation.validation_worker(args)
            detail = json.loads((artifacts / f"{engine}-validation.json").read_text())
            return code, detail

    def test_validation_worker_emits_receipt_and_rejects_misordered_results(self):
        sql = "SELECT * FROM tbl ORDER BY k ASC, label DESC LIMIT 5"
        ref = [(1, "b"), (1, "a"), (2, "z")]
        code, detail = self._run_worker(sql, "redis", ref, ref, columns=["k", "label"])
        self.assertEqual(code, 0)
        self.assertEqual(detail["status"], "ok")
        self.assertEqual(detail["validation"], {
            "mode": "ordered_peers",
            "has_order_by": True,
            "total_order_keys": 2,
            "resolved_order_keys": 2,
            "unprojected_order_keys": 0,
            "null_order": "postgres",
            "limit": 5,
            "limit_reached": False,
            "limit_tie_handling": "not_reached",
        })

        # Reversed distinct keys fail as status="mismatch" and retain receipt.
        bad = [(2, "z"), (1, "b"), (1, "a")]
        code, detail = self._run_worker(sql, "redis", ref, bad, columns=["k", "label"])
        self.assertEqual(code, 1)
        self.assertEqual(detail["status"], "mismatch")
        self.assertIn("ordering mismatch", detail["error"])
        self.assertEqual(detail["validation"]["mode"], "ordered_peers")

    def test_validation_worker_limit_boundary_mismatch_flag(self):
        sql = "SELECT x, y FROM t ORDER BY x ASC LIMIT 2"
        code, detail = self._run_worker(sql, "redis", [(1, "a"), (2, "b")], [(1, "a"), (2, "c")])
        self.assertEqual(code, 1)
        self.assertEqual(detail["status"], "mismatch")
        self.assertTrue(detail.get("limit_boundary_mismatch"))
        sanitized = ordering.validation_record(detail)
        self.assertTrue(sanitized["limit_boundary_mismatch"])

    def test_validation_record_sanitizes_unknown_fields(self):
        raw = {
            "validation": {
                "mode": "ordered_peers",
                "has_order_by": True,
                "total_order_keys": 2,
                "resolved_order_keys": 2,
                "unprojected_order_keys": 0,
                "null_order": "postgres",
                "secret_sql": "SELECT 'LITERAL'",
            }
        }
        cleaned = ordering.validation_record(raw)
        self.assertNotIn("secret_sql", cleaned)
        self.assertEqual(cleaned["mode"], "ordered_peers")
        self.assertIsNone(ordering.validation_record({"validation": {"mode": "unknown"}}))
        self.assertIsNone(ordering.validation_record({}))

    def test_all_published_olap_benchmark_queries_parse_cleanly(self):
        corpus = Path(__file__).resolve().parent / "results" / "arrow-star-batches-sf01-ec2-2026-12-11"
        if not corpus.is_dir():
            self.skipTest("published OLAP query corpus directory absent")
        counts = {}
        prefix_queries = []
        for suite in ("ssb", "tpch", "tpcds"):
            qdir = corpus / suite / "queries"
            for sql_file in sorted(qdir.glob("*.sql"), key=lambda p: [int(x) for x in p.stem.split(".")]):
                spec = ordering.parse_order_spec(sql_file.read_text())
                scope = ordering.validation_scope(spec, row_count=0)
                counts[scope["mode"]] = counts.get(scope["mode"], 0) + 1
                if scope["mode"] == "ordered_prefix_peers":
                    prefix_queries.append((f"{suite}/{sql_file.stem}", len(spec.keys), spec.total_order_keys))
                if spec.has_order_by:
                    self.assertGreater(len(spec.keys), 0, f"{suite}/{sql_file.stem} had 0 resolved keys")
        self.assertEqual(counts, {"multiset": 16, "ordered_peers": 115, "ordered_prefix_peers": 3})
        self.assertEqual(prefix_queries, [("tpcds/18", 4, 7), ("tpcds/65", 2, 4), ("tpcds/73", 3, 4)])


    def test_run_query_emits_validation_scope_receipts_and_rejects_misordered_engine(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            private = root / "private"
            output = root / "output"
            (output / "tpch" / "queries").mkdir(parents=True)
            private.mkdir()
            (private / "connection.json").write_text(json.dumps({"uri": "synthetic"}))
            (output / "tpch" / "queries" / "1.sql").write_text(
                "SELECT k, v FROM t ORDER BY k ASC LIMIT 5"
            )

            def fake_runner(cmd, **kwargs):
                phase = cmd[cmd.index("--phase") + 1]
                engine = cmd[cmd.index("--engine") + 1]
                artifacts = Path(cmd[cmd.index("--artifacts") + 1])
                if phase == "engine":
                    rows = [(1, "a"), (2, "b")] if engine == "duckdb" else [(2, "b"), (1, "a")]
                    status = {
                        "pid": 100,
                        "phase": "export",
                        "columns": 2,
                        "column_names": ["k", "v"],
                        "rows": len(rows),
                        f"{engine}_warmup_seconds": 0.01,
                        f"{engine}_seconds": [0.01, 0.01, 0.01],
                        f"{engine}_median_seconds": 0.01,
                        f"{engine}_status": "executed",
                        "artifacts": {
                            str(i): isolation.dump_rows(artifacts / f"{engine}-{i}.pickle", 2, rows)
                            for i in range(4)
                        },
                    }
                    (artifacts / f"{engine}.json").write_text(json.dumps(status))
                    return argparse.Namespace(returncode=0, stdout="", stderr="")
                scratch = Path(cmd[cmd.index("--scratch") + 1])
                val_args = argparse.Namespace(
                    output=output, suite="tpch", query="1", engine=engine,
                    artifacts=artifacts, scratch=scratch,
                )
                code = isolation.validation_worker(val_args)
                return argparse.Namespace(returncode=code, stdout="", stderr="")

            args = argparse.Namespace(
                suite="tpch", query="1", private=private, output=output,
                duckdb_only=False, include_duckdb_adbc=False,
                include_postgresql=False, include_clickhouse=False,
            )
            record = isolation.run_query(args, runner=fake_runner)
            self.assertEqual(record["duckdb_status"], "ok")
            self.assertEqual(record["duckdb_validation"]["mode"], "ordered_peers")
            self.assertEqual(record["duckdb_validation"]["null_order"], "duckdb")
            self.assertEqual(record["redis_status"], "mismatch")
            self.assertIn("ordering mismatch", record["redis_error"])
            self.assertEqual(record["redis_validation"]["mode"], "ordered_peers")
            self.assertEqual(record["redis_validation"]["null_order"], "postgres")

            emitted = json.loads((output / "tpch" / "queries.jsonl").read_text().splitlines()[0])
            self.assertEqual(emitted["duckdb_validation"], record["duckdb_validation"])
            self.assertEqual(emitted["redis_validation"], record["redis_validation"])

    def test_setup_metadata_emits_new_scope_without_relabeling_historical_scope(self):
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as tmp:
            private = Path(tmp)
            args = argparse.Namespace(
                suite="tpch", scale_factor=Decimal("0.1"), private=private,
                duckdb_only=True, include_duckdb_adbc=False,
            )
            with patch("importlib.metadata.version", return_value="0.0.0"), patch("isolation.cgroup_limit", return_value=None):
                meta = run.setup_metadata(args, 4, None, {"table": "supplier", "source_rows": 1000, "expected_rows": 1000}, None, None)
            self.assertEqual(meta["ordering_validation"], ordering.ORDERING_VALIDATION_SCOPE)
            self.assertNotEqual(
                meta["ordering_validation"],
                "row multiset (duplicates preserved); output ordering not validated",
            )


if __name__ == "__main__":
    unittest.main()
