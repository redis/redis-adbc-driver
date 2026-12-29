# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.

import unittest

from flexdiff import compare_case, corpus_cases, transitions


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

    def test_baseline_transitions_require_unchanged_ram_for_a_fix(self):
        sql = "SELECT n FROM sample"

        def result(case_id, ram, flex):
            return {"file": "probe.json", "id": case_id,
                    **compare_case({"sql": sql}, [rows(ram)], [rows(flex)])}

        prior = [
            result("fixed", [1], []),
            result("lost-row", [1], []),
            result("regression", [1], [1]),
            result("open", [1], []),
        ]
        candidate = [
            result("fixed", [1], [1]),
            result("lost-row", [], []),
            result("regression", [1], []),
            result("open", [1], []),
        ]
        self.assertEqual(transitions(prior, candidate), {
            "fixed": ["probe.json:fixed"],
            "regressed": ["probe.json:regression"],
            "still_different": ["probe.json:open"],
            "ram_changed": ["probe.json:lost-row"],
        })

    def test_probe_matrix_expands_and_preserves_schema_template(self):
        matrix = {"queries": {
            "rows": "SELECT n FROM {{schema}}_app WHERE {{predicate}}",
            "count": "SELECT count(*) FROM {{schema}}_app WHERE {{predicate}}",
        }, "predicates": {"equal": "n = 1", "set": "n IN (1, 2)"}}
        generated = corpus_cases({"probe_matrix": matrix})
        self.assertEqual([c["id"] for c in generated],
                         ["rows-equal", "rows-set", "count-equal", "count-set"])
        self.assertEqual(generated[-1]["sql"], "SELECT count(*) FROM {{schema}}_app WHERE n IN (1, 2)")
        with self.assertRaisesRegex(ValueError, "unique case IDs"):
            corpus_cases({"cases": [{"id": "rows-equal", "sql": "SELECT 1"}], "probe_matrix": matrix})
