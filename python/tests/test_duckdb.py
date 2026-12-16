"""Run explicitly: pytest --duckdb would be ambiguous; use RUN_DUCKDB_TESTS=1.

CI builds the upstream v2.0 scanner against the installed DuckDB patch release.
ADBC_SCANNER_EXTENSION selects that local build. Otherwise use the signed
Query.Farm repository; installation/loading errors are never silently skipped.
"""

import os
from decimal import Decimal

import pytest
from mode_options import MANAGED_DB_OPTIONS

pytestmark = pytest.mark.skipif(
    os.environ.get("RUN_DUCKDB_TESTS") != "1",
    reason="set RUN_DUCKDB_TESTS=1 to install/load the ADBC scanner",
)


def test_duckdb_read_join_ingest_execute_and_transaction_rejection(
    uri, connection, tmp_path, monkeypatch
):
    import duckdb
    from adbc_driver_redis import _driver_path
    from adbc_driver_redis.manifest import install_manifest

    install_manifest(_driver_path(), directory=tmp_path)
    monkeypatch.setenv("ADBC_DRIVER_PATH", str(tmp_path))
    monkeypatch.setenv("QUERY_FARM_TELEMETRY_OPT_OUT", "1")
    scanner = os.environ.get("ADBC_SCANNER_EXTENSION")
    config = {"extension_directory": str(tmp_path / "extensions")}
    if scanner:
        config["allow_unsigned_extensions"] = True
    db = duckdb.connect(config=config)

    def literal(s):
        return "'" + s.replace("'", "''") + "'"

    managed_options = ", ".join(
        f'"{key}" {literal(value)}' for key, value in MANAGED_DB_OPTIONS.items()
    )
    attach_options = f"TYPE adbc, driver 'redis', {managed_options}"

    try:
        if scanner:
            db.execute(f"LOAD {literal(scanner)}")
        else:
            db.execute("SET allow_extension_repositories = 'allowed'")
            db.execute(
                "CREATE OR REPLACE EXTENSION REPOSITORY query_farm "
                "WITH PREFIX 'https://duckdb-extensions.query.farm'"
            )
            db.execute("INSTALL adbc_scanner FROM query_farm")
            db.execute("LOAD adbc_scanner FROM query_farm")
        db.execute(f"ATTACH {literal(uri)} AS r ({attach_options})")
        db.execute(
            "CALL adbc_execute('r', 'DROP TABLE IF EXISTS it_python_duckdb')"
        ).fetchall()
        try:
            inserted = db.execute(
                "SELECT * FROM adbc_insert('r', 'it_python_duckdb', (SELECT * FROM (VALUES (1, 'US'), (2, 'CA')) v(id,country)), mode := 'create')"
            ).fetchall()
            assert inserted
            assert db.execute("SELECT count(*) FROM r.it_python_duckdb").fetchall() == [
                (2,)
            ]
            assert db.execute(
                "SELECT * FROM r.public.it_python_duckdb ORDER BY id"
            ).fetchall() == [(1, "US"), (2, "CA")]
            assert db.execute(
                "SELECT country, label FROM r.public.it_python_duckdb JOIN (VALUES (1,'one'),(2,'two')) x(k,label) ON id=k ORDER BY id"
            ).fetchall() == [("US", "one"), ("CA", "two")]
            assert db.execute(
                "SELECT * FROM adbc_scan('r', 'SELECT count(*) AS n FROM it_python_duckdb WHERE id=1')"
            ).fetchall() == [(1,)]
            db.execute(
                "CALL adbc_execute('r', 'INSERT INTO it_python_duckdb VALUES (3, ''GB'')')"
            ).fetchall()
            assert db.execute(
                "SELECT count(*) FROM r.public.it_python_duckdb"
            ).fetchall() == [(3,)]
            # Current adbc_scanner supports implicit autocommit catalog writes
            # for this driver. Explicit transactions must still be rejected.
            db.execute(
                "INSERT INTO r.public.it_python_duckdb VALUES (4,'FR')"
            ).fetchall()
            assert db.execute(
                "SELECT count(*) FROM r.public.it_python_duckdb"
            ).fetchall() == [(4,)]
            db.execute(
                "CREATE TABLE r.public.it_python_duckdb_ctas AS SELECT 9 AS id"
            ).fetchall()
            assert db.execute(
                "SELECT * FROM r.public.it_python_duckdb_ctas"
            ).fetchall() == [(9,)]
            for statement in (
                "INSERT INTO r.public.it_python_duckdb VALUES (5,'DE')",
                "CALL adbc_execute('r', 'INSERT INTO it_python_duckdb VALUES (5, ''DE'')')",
                "SELECT * FROM adbc_insert('r', 'it_python_duckdb', (SELECT 5 AS id, 'DE' AS country), mode := 'append')",
            ):
                db.execute("BEGIN")
                with pytest.raises(duckdb.Error, match="(?i)autocommit|transaction"):
                    db.execute(statement).fetchall()
                db.execute("ROLLBACK")
                assert db.execute(
                    "SELECT count(*) FROM r.public.it_python_duckdb"
                ).fetchall() == [(4,)]
            plan = db.execute(
                "EXPLAIN SELECT country FROM r.public.it_python_duckdb WHERE id=1"
            ).fetchall()
            print("DuckDB filter plan:", plan)
            # Enough rows for each of the driver's default eight partitions,
            # with NULL strings and exact decimals.
            db.execute(
                "SELECT * FROM adbc_insert('r', 'it_python_duckdb_parts', (SELECT i AS id, "
                "CASE WHEN i % 7 = 0 THEN NULL ELSE ['US', 'CA', 'GB'][i % 3 + 1] END AS country, "
                "CASE WHEN i % 11 = 0 THEN NULL ELSE CAST(i * 0.01 AS DECIMAL(18, 2)) END AS amount "
                "FROM range(1, 2001) t(i)), mode := 'create')"
            ).fetchall()
            db.execute("DETACH r")
            db.execute(
                f"ATTACH {literal(uri)} AS r ({attach_options}, READ_ONLY)"
            )
            assert db.execute(
                "SELECT count(*) FROM r.public.it_python_duckdb"
            ).fetchall() == [(4,)]
            # Scanner ec1f2c2c06 and later read READ_ONLY tables in autocommit
            # through ExecutePartitions/ReadPartition on separate connections.
            # Older builds stream serially; the results must be identical.
            db.execute("SET threads = 4")
            expected = [
                (
                    i,
                    None if i % 7 == 0 else ("US", "CA", "GB")[i % 3],
                    None if i % 11 == 0 else Decimal(i).scaleb(-2),
                )
                for i in range(1, 2001)
            ]
            assert db.execute(
                "SELECT id, country, amount FROM r.public.it_python_duckdb_parts ORDER BY id"
            ).fetchall() == expected
            window = [row for row in expected if 100 <= row[0] <= 1500]
            assert db.execute(
                "SELECT count(*), count(country), sum(amount) "
                "FROM r.public.it_python_duckdb_parts WHERE id BETWEEN 100 AND 1500"
            ).fetchall() == [
                (
                    len(window),
                    sum(row[1] is not None for row in window),
                    sum(row[2] for row in window if row[2] is not None),
                )
            ]
            assert db.execute(
                "SELECT count(*) FROM r.public.it_python_duckdb_parts WHERE country IS NULL"
            ).fetchall() == [(sum(row[1] is None for row in expected),)]
            assert db.execute(
                "SELECT p.country, count(*) FROM r.public.it_python_duckdb_parts p "
                "JOIN r.public.it_python_duckdb o USING (country) GROUP BY ALL ORDER BY 1"
            ).fetchall() == sorted(
                (country, sum(row[1] == country for row in expected))
                for country in {"US", "CA", "GB"}
            )
            with pytest.raises(duckdb.Error, match="(?i)read.only"):
                db.execute(
                    "CALL adbc_execute('r', 'DELETE FROM it_python_duckdb')"
                ).fetchall()
        finally:
            with connection.cursor() as cur:
                cur.execute("DROP TABLE IF EXISTS it_python_duckdb")
                cur.execute("DROP TABLE IF EXISTS it_python_duckdb_ctas")
                cur.execute("DROP TABLE IF EXISTS it_python_duckdb_parts")
    finally:
        db.close()
