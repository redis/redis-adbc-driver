"""Adapter checks for exact numeric metadata and dialect export provenance."""
import tempfile
import unittest
from decimal import Decimal
from pathlib import Path
from types import SimpleNamespace

from comparison_adapters import arrow_rows, export_queries, query_sql


class ComparisonAdapterTests(unittest.TestCase):
    def test_numeric_text_decoding_requires_postgres_type_metadata(self):
        class Column:
            def __init__(self, values): self.values = values
            def to_pylist(self): return self.values
        table = SimpleNamespace(schema=[SimpleNamespace(metadata={b'POSTGRESQL:type': b'numeric'}),
                                        SimpleNamespace(metadata={b'POSTGRESQL:type': b'text'})],
                                columns=[Column(['0.575', None]), Column(['001', '9'])])
        self.assertEqual(arrow_rows(table, True), [(Decimal('0.575'), '001'), (None, '9')])
        self.assertEqual(arrow_rows(table, False)[0], ('0.575', '001'))

    def test_ssb_rejects_fractionally_scaled_calendar(self):
        try:
            import duckdb
        except ImportError:
            self.skipTest('optional duckdb unavailable')
        from run import prepare
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with duckdb.connect(str(root / 'ssb-sf0.1.duckdb')) as c:
                c.execute('CREATE TABLE date_ AS SELECT range AS d_datekey FROM range(255)')
            with self.assertRaisesRegex(ValueError, 'fixed 2557-row calendar'):
                prepare('ssb', root, root / 'queries', Decimal('0.1'))

    def test_dialect_export_keeps_original_and_worker_reads_export(self):
        try:
            import sqlglot
        except ImportError:
            self.skipTest('optional sqlglot unavailable')
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root / 'tpch' / 'queries'
            folder.mkdir(parents=True)
            original = "SELECT EXTRACT(year FROM DATE '1994-01-01') AS y;"
            (folder / '1.sql').write_text(original)
            export_queries(folder, ['postgresql', 'clickhouse'])
            self.assertEqual((folder / '1.sql').read_text(), original)
            for engine in ['postgresql', 'clickhouse']:
                args = SimpleNamespace(output=root, suite='tpch', engine=engine, query='1')
                exported = query_sql(args, original)
                self.assertEqual(exported, (folder / engine / '1.sql').read_text())
                self.assertTrue(sqlglot.parse_one(exported, read='postgres' if engine == 'postgresql' else engine))


if __name__ == '__main__':
    unittest.main()
