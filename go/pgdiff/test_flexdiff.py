# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.

import unittest

from flexdiff import compare_case


def rows(values, field=("n", "int64", True)):
    return {"types": ["int64"], "fields": [list(field)], "rows": [[v] for v in values]}


class CompareCaseTests(unittest.TestCase):
    def compare(self, sql, ram, flex):
        return compare_case({"sql": sql}, [ram], [flex])["status"]

    def test_unordered_rows_preserve_multiplicity(self):
        sql = "SELECT n FROM sample"
        self.assertEqual(self.compare(sql, rows([1, 2, 1]), rows([2, 1, 1])), "pass")
        self.assertEqual(self.compare(sql, rows([1, 2, 1]), rows([2, 1])), "fail")

    def test_ordered_rows_preserve_order(self):
        sql = "SELECT n FROM sample ORDER BY n"
        self.assertEqual(self.compare(sql, rows([1, 2]), rows([2, 1])), "fail")

    def test_arrow_field_differences(self):
        sql = "SELECT n FROM sample"
        expected = rows([1])
        for field in (("alias", "int64", True), ("n", "int32", True), ("n", "int64", False)):
            with self.subTest(field=field):
                self.assertEqual(self.compare(sql, expected, rows([1], field)), "fail")

    def test_errors_compare_state_and_status(self):
        sql = "SELECT CAST('bad' AS BIGINT)"
        error = {"sqlstate": "22P02", "adbc_status": "INVALID_ARGUMENT", "message": "one"}
        self.assertEqual(self.compare(sql, error, {**error, "message": "two"}), "pass")
        self.assertEqual(self.compare(sql, error, {**error, "sqlstate": None}), "fail")
        self.assertEqual(self.compare(sql, error, {**error, "adbc_status": "IO"}), "fail")
        self.assertEqual(self.compare(sql, error, rows([])), "fail")

    def test_multi_step_case_compares_affected_rows(self):
        case = {"steps": [
            {"sql": "UPDATE sample SET n = 3", "update": True},
            {"sql": "SELECT n FROM sample"},
        ]}
        report = compare_case(case, [{"affected": 2}, rows([3])], [{"affected": 1}, rows([3])])
        self.assertEqual(report["status"], "fail")
        self.assertEqual([o["status"] for o in report["outcomes"]], ["fail", "pass"])
