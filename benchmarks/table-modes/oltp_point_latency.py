"""Compare warm ADBC point reads and redis-py on the Go point-latency fixture."""

import contextlib
import json
import os
import sys
import time

import adbc_driver_manager as manager
import adbc_driver_manager.dbapi as adbc
import pyarrow as pa
import redis


def read_points(uri, driver):
    modes = ["managed", "unmanaged", "live", "redis_py"]
    api = os.environ.get("REDIS_OLTP_PYTHON_API", "dbapi")
    assert api in ("dbapi", "prepared", "lowlevel")
    samples = {mode: [] for mode in modes}
    retained = []
    with contextlib.ExitStack() as stack:
        raw = stack.enter_context(
            redis.Redis.from_url(uri, protocol=3, ssl_ca_certs=os.environ["SSL_CERT_FILE"])
        )
        assert redis.connection.HIREDIS_AVAILABLE, "redis-py requires hiredis"
        with raw.client() as direct:
            assert "Hiredis" in type(direct.connection._parser).__name__
        cursors = {}
        for mode in modes[:-1]:
            options = {
                "uri": uri,
                "adbc.redis.flex": "false",
                "adbc.redis.live_tables": "true",
                "adbc.redis.backend": os.environ.get("REDIS_OLTP_POINT_BACKEND", "native"),
            }
            if api == "lowlevel":
                database = stack.enter_context(contextlib.closing(manager.AdbcDatabase(driver=driver, **options)))
                conn = stack.enter_context(contextlib.closing(manager.AdbcConnection(database)))
                conn.set_autocommit(True)
                cursors[mode] = stack.enter_context(contextlib.closing(manager.AdbcStatement(conn)))
            else:
                conn = stack.enter_context(adbc.connect(driver=driver, autocommit=True, db_kwargs=options))
                cursors[mode] = stack.enter_context(conn.cursor())
        for round_index in range(7):
            for mode in modes:
                for index in range(-1, 96):
                    row = (index * 997 + round_index * 271) % 1000 + 1 if index >= 0 else 1
                    key = f"point-latency:{row}"
                    expected = (row, row * 3, f"row-{row}")
                    if mode == "redis_py":
                        started = time.perf_counter_ns()
                        fields = raw.hmget(key, "id", "amount", "label")
                        values = (int(fields[0]), int(fields[1]), fields[2].decode())
                        elapsed = time.perf_counter_ns() - started
                    else:
                        table = "redis_live.oltp_live" if mode == "live" else f"oltp_{mode}"
                        predicate = f"__rowid={row}" if mode == "managed" else f"__key='{key}'"
                        cursor = cursors[mode]
                        query = f"SELECT id,amount,label FROM {table} WHERE {predicate}"
                        if api == "prepared":
                            parameter = row if mode == "managed" else key
                            predicate = "__rowid=?" if mode == "managed" else "__key=?"
                            query = f"SELECT id,amount,label FROM {table} WHERE {predicate}"
                        started = time.perf_counter_ns()
                        if api == "lowlevel":
                            cursor.set_sql_query(query)
                            cursor.prepare()
                            handle, _ = cursor.execute_query()
                            with pa.RecordBatchReader.from_stream(handle) as reader:
                                result = reader.read_all()
                        else:
                            cursor.execute(query, (parameter,) if api == "prepared" else None)
                            result = cursor.fetch_arrow_table()
                        elapsed = time.perf_counter_ns() - started
                        assert result.num_rows == 1
                        assert result.column_names == ["id", "amount", "label"]
                        assert result.schema.types == [pa.int64(), pa.int64(), pa.string()]
                        values = tuple(column[0].as_py() for column in result.columns)
                        if round_index == 0 and index == 0:
                            retained.append((result, expected))
                    assert values == expected, (mode, row, values)
                    if round_index > 0 and index >= 0:
                        samples[mode].append(elapsed)
            modes.reverse()
    # Imported batches must own their buffers after stream, statement, and
    # connection release, even when subsequent point results were produced.
    for table, expected in retained:
        assert tuple(column[0].as_py() for column in table.columns) == expected
    return samples


if __name__ == "__main__":
    print(json.dumps(read_points(os.environ["REDIS_SNAPSHOT_URI"], sys.argv[1])))
