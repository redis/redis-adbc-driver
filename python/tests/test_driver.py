import warnings

import adbc_driver_manager.dbapi as manager
import pytest
from adbc_driver_redis import dbapi
from adbc_driver_redis.manifest import install_manifest


def test_dbapi_and_polars(uri):
    import polars as pl

    with warnings.catch_warnings():
        warnings.simplefilter("error")
        with dbapi.connect(uri, db_kwargs={"adbc.redis.schema_ownership": "managed", "adbc.redis.default_schema": "public", "adbc.redis.live_tables": "false"}) as conn, conn.cursor() as cur:
            cur.execute("SELECT 1 AS one")
            assert cur.fetchall() == [(1,)]
        assert pl.read_database_uri(
            "SELECT 1 AS one", uri, engine="adbc"
        ).to_dicts() == [{"one": 1}]
    from adbc_driver_rediss.dbapi import connect

    assert connect is dbapi.connect


def test_manual_transactions_rejected_for_live_connections(uri):
    with pytest.raises(manager.NotSupportedError, match="requires a managed table connection"):
        dbapi.connect(uri, autocommit=False)


def test_managed_manual_transaction(uri, connection):
    from uuid import uuid4

    first = "it_transaction_a_" + uuid4().hex
    second = "it_transaction_b_" + uuid4().hex
    managed = {
        "adbc.redis.schema_ownership": "managed",
        "adbc.redis.default_schema": "public",
        "adbc.redis.live_tables": "false",
    }
    with connection.cursor() as peer:
        try:
            for table in (first, second):
                peer.execute(f"CREATE TABLE {table} (v INTEGER)")
                peer.execute(f"INSERT INTO {table} VALUES (1)")
            with dbapi.connect(uri, db_kwargs=managed, autocommit=False) as conn:
                with conn.cursor() as cur:
                    cur.execute(f"UPDATE {first} SET v=2")
                    cur.execute(f"UPDATE {second} SET v=3")
                    query = f"SELECT a.v,b.v FROM {first} a CROSS JOIN {second} b"
                    peer.execute(query)
                    assert peer.fetchone() == (1, 1)
                    conn.commit()
                    peer.execute(query)
                    assert peer.fetchone() == (2, 3)

                    cur.execute(f"UPDATE {first} SET v=4")
                    cur.execute(f"UPDATE {second} SET v=5")
                    peer.execute(f"UPDATE {second} SET v=6")
                    with pytest.raises(manager.Error) as conflict:
                        conn.commit()
                    assert conflict.value.sqlstate == "40001"
                    peer.execute(query)
                    assert peer.fetchone() == (2, 6)

                    cur.execute(f"UPDATE {first} SET v=7")
                    cur.execute(f"UPDATE {second} SET v=8")
                    conn.rollback()
                    peer.execute(query)
                    assert peer.fetchone() == (2, 6)
        finally:
            for table in (first, second):
                peer.execute(f"DROP TABLE IF EXISTS {table}")


def test_manifest_discovery(uri, tmp_path, monkeypatch):
    from adbc_driver_redis import _driver_path

    paths = install_manifest(_driver_path(), directory=tmp_path)
    assert [p.name for p in paths] == ["redis.toml", "rediss.toml"]
    monkeypatch.setenv("ADBC_DRIVER_PATH", str(tmp_path))
    for driver in (None, "redis", str(paths[0])):
        with (
            manager.connect(driver=driver, uri=uri, autocommit=True, db_kwargs={"adbc.redis.schema_ownership": "managed", "adbc.redis.default_schema": "public", "adbc.redis.live_tables": "false"}) as conn,
            conn.cursor() as cur,
        ):
            cur.execute("SELECT 1")
            assert cur.fetchone() == (1,)
    # Validate that TLS scheme discovery reaches this driver, without needing
    # a TLS server or accepting an insecure connection.
    assert paths[0].read_text() == paths[1].read_text()


def test_collation(connection):
    with connection.cursor() as cur:
        cur.execute("DROP TABLE IF EXISTS it_python_collation")
        try:
            cur.execute('CREATE TABLE it_python_collation (name text COLLATE "C")')
            cur.execute(
                "INSERT INTO it_python_collation VALUES ('apple'), ('Banana'), ('cherry'), ('_x')"
            )
            cur.execute(
                'SELECT name FROM it_python_collation ORDER BY name COLLATE "C"'
            )
            assert cur.fetchall() == [("Banana",), ("_x",), ("apple",), ("cherry",)]
            cur.execute(
                "SELECT collation_name FROM information_schema.columns WHERE table_name='it_python_collation'"
            )
            assert cur.fetchone() == ("C",)
            with pytest.raises(manager.Error) as error:
                cur.execute('SELECT name COLLATE "missing" FROM it_python_collation')
            assert error.value.sqlstate == "42704"
        finally:
            cur.execute("DROP TABLE it_python_collation")


def test_live_mode_is_native_default(uri):
    from uuid import uuid4

    name = "it_live_default_" + uuid4().hex
    with dbapi.connect(uri) as conn, conn.cursor() as cur:
        cur.execute("SELECT current_schema()")
        assert cur.fetchone() == ("redis_live",)
        cur.execute(f"CREATE TABLE {name} (n BIGINT)")
        try:
            cur.execute(f"INSERT INTO {name} (n) VALUES (42)")
            cur.execute(f"SELECT __key,n FROM {name}")
            key, value = cur.fetchone()
            assert key.startswith(f"redis_live:{name}-")
            assert value == 42
        finally:
            # Live DROP preserves data: explicitly delete sample HASHes first.
            cur.execute(f"DELETE FROM {name}")
            cur.execute(f"DROP TABLE {name}")
