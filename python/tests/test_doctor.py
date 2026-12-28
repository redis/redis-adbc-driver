"""Diagnostic failures must be actionable without exposing connection secrets."""

import io
import sys
from types import SimpleNamespace

import pytest

from adbc_driver_redis import doctor


@pytest.fixture
def installed(monkeypatch):
    monkeypatch.setattr(doctor, "_driver_path", lambda: "/test/driver.so")
    monkeypatch.setattr(doctor.ctypes, "CDLL", lambda path: SimpleNamespace(AdbcDriverInit=object()))
    monkeypatch.setattr(doctor, "_capabilities", lambda *args, **kwargs: [])


def test_offline_does_not_connect(installed, monkeypatch):
    monkeypatch.setattr(doctor, "_capabilities", lambda *args: pytest.fail("offline probed the server"))
    monkeypatch.setattr(doctor, "_query", lambda *args: pytest.fail("offline connected"))
    output = io.StringIO()
    assert doctor.diagnose(output=output) == 0
    assert "SKIP: Connection" in output.getvalue()


def test_missing_library(monkeypatch):
    def missing():
        raise FileNotFoundError("sensitive path")

    monkeypatch.setattr(doctor, "_driver_path", missing)
    output = io.StringIO()
    assert doctor.diagnose(output=output) == 1
    assert "--force-reinstall" in output.getvalue()
    assert "sensitive" not in output.getvalue()


@pytest.mark.parametrize("error,hint", [
    ("WRONGPASS", "Authentication failed"),
    ("NOPERM FT._LIST", "denied a command"),
    ("failed to connect to Redis Cluster: NOPERM this user has no permissions to run the 'cluster|shards' command",
     "+cluster|shards +cluster|slots +command"),
    ("x509 certificate", "TLS failed"),
    ("search (RediSearch) module", "Search is unavailable"),
    ("Flex capability probe did not become visible in Search", "Flex mode setup failed"),
    ("Flex mode does not support live tables", "--mode unmanaged"),
    ("snapshot initialization requires a database without existing search indexes", "--mode unmanaged, or --mode live outside Flex"),
    ("redis_live already exists as a managed schema", "DROP SCHEMA redis_live CASCADE"),
    ("Invalid State: [redis] snapshot catalogs require maxmemory-policy noeviction", "eviction policy must be noeviction"),
    ("i/o timeout", "timed out"),
    ("unknown failure", "Connection/query failed"),
])
def test_errors_are_redacted(installed, monkeypatch, error, hint):
    secret = "rediss://user:secret@host:1234/0?client_name=private"

    def fail(*args):
        raise RuntimeError(f"{error}: {secret}")

    monkeypatch.setattr(doctor, "_query", fail)
    output = io.StringIO()
    assert doctor.diagnose(uri=secret, output=output) == 1
    assert hint in output.getvalue()
    assert "secret" not in output.getvalue()
    assert "private" not in output.getvalue()


def test_manifest_checks(installed, monkeypatch):
    calls = []

    def query(*args):
        calls.append(args)
        if len(args) == 1:
            return "native", {"lib_name": "adbc-redis(go-redis,managed)", "lib_version": "v1.2.3"}
        if args[1] == "redis":
            return "arrow", {"lib_name": "adbc-redis(arrow,managed)", "lib_version": "v1.2.4"}
        return "native", None

    monkeypatch.setattr(doctor, "_query", query)
    output = io.StringIO()
    assert doctor.diagnose(uri="redis://host", check_manifests=True, output=output) == 0
    assert calls == [("redis://host",), ("redis://host", "redis"), ("redis://host", "rediss")]
    result = output.getvalue()
    assert "INFO: Redis transport: go-redis." in result
    assert "INFO: CLIENT SETINFO sent: LIB-NAME adbc-redis(go-redis,managed), LIB-VER v1.2.3." in result
    assert "driver='redis' Redis transport: Arrow." in result
    assert "driver='redis' CLIENT SETINFO sent: LIB-NAME adbc-redis(arrow,managed), LIB-VER v1.2.4." in result
    assert "driver='rediss' Redis transport: go-redis." in result
    assert "driver='rediss' CLIENT SETINFO details unavailable from this driver." in result


def test_capability_report_precedes_failed_sql(installed, monkeypatch):
    events = []

    def capabilities(uri, *, mode, ca_file):
        assert (mode, ca_file) == ("unmanaged", "test-ca.pem")
        events.append("capabilities")
        return [
            {"name": "Connection checks", "checks": [
                {"name": "RESP3", "status": "supported"},
                {"name": "Redis Search (FT._LIST)", "status": "denied"},
                {"name": "maxmemory-policy noeviction", "status": "unknown"},
            ]},
            {"name": "Arrow transport commands (optional)", "checks": [
                {"name": "ARROW.HMGET", "status": "supported"},
                {"name": "ARROW.HGETALL", "status": "missing"},
            ]},
        ]

    def query(*args, **kwargs):
        events.append("query")
        raise RuntimeError("NOPERM private credential")

    monkeypatch.setattr(doctor, "_capabilities", capabilities)
    monkeypatch.setattr(doctor, "_query", query)
    output = io.StringIO()
    assert doctor.diagnose(uri="rediss://host", mode="unmanaged", ca_file="test-ca.pem", output=output) == 1
    assert events == ["capabilities", "query"]
    result = output.getvalue()
    assert "SUPPORTED: ARROW.HMGET" in result
    assert "MISSING: ARROW.HGETALL" in result
    assert "DENIED: Redis Search (FT._LIST)" in result
    assert "UNKNOWN: maxmemory-policy noeviction" in result
    assert "private credential" not in result


def test_older_library_can_still_pass_sql(installed, monkeypatch):
    from adbc_driver_manager import NotSupportedError

    def capabilities(*args, **kwargs):
        raise NotSupportedError("old library private value")

    monkeypatch.setattr(doctor, "_capabilities", capabilities)
    monkeypatch.setattr(doctor, "_query", lambda *args: ("native", None))
    output = io.StringIO()
    assert doctor.diagnose(uri="redis://host", output=output) == 0
    assert "UNKNOWN: Server capability report unavailable" in output.getvalue()
    assert "old library private value" not in output.getvalue()


def test_manifest_failure(installed, monkeypatch):
    def query(uri, driver=None):
        if driver:
            raise RuntimeError("private manifest failure")

    monkeypatch.setattr(doctor, "_query", query)
    output = io.StringIO()
    assert doctor.diagnose(uri="redis://host", check_manifests=True, output=output) == 1
    assert "install-manifest --user" in output.getvalue()
    assert "private" not in output.getvalue()


@pytest.mark.parametrize("rows,has_identity", [([(1,)], True), ([(1,)], False), ([], False), ([(2,)], False)])
def test_query_fetches_and_closes(monkeypatch, rows, has_identity):
    from contextlib import contextmanager
    from adbc_driver_manager import NotSupportedError
    from adbc_driver_redis import dbapi

    events = []

    class Cursor:
        def execute(self, sql):
            events.append(sql)

        def fetchall(self):
            events.append("fetch")
            return rows

    @contextmanager
    def cursor():
        try:
            yield Cursor()
        finally:
            events.append("cursor closed")

    @contextmanager
    def connect(uri, **kwargs):
        assert kwargs["db_kwargs"]["adbc.redis.read_timeout"] == "5s"
        def get_option(key):
            if key == "adbc.redis.backend":
                return "native"
            assert key == "adbc.redis.client_setinfo"
            if not has_identity:
                raise NotSupportedError("Unknown option")
            return '{"lib_name":"adbc-redis(go-redis,managed)","lib_version":"v1.2.3"}'

        try:
            yield SimpleNamespace(cursor=cursor, adbc_connection=SimpleNamespace(get_option=get_option))
        finally:
            events.append("connection closed")

    monkeypatch.setattr(dbapi, "connect", connect)
    if rows == [(1,)]:
        identity = {"lib_name": "adbc-redis(go-redis,managed)", "lib_version": "v1.2.3"} if has_identity else None
        assert doctor._query("redis://host") == ("native", identity)
    else:
        with pytest.raises(ValueError, match="Unexpected"):
            doctor._query("redis://host")
    assert events == ["SELECT 1 AS one", "fetch", "cursor closed", "connection closed"]


def test_cli_offline_ignores_environment(installed, monkeypatch, capsys):
    from adbc_driver_redis.__main__ import main

    monkeypatch.setenv("REDIS_URI", "redis://secret")
    monkeypatch.setattr(sys, "argv", ["redis", "doctor", "--offline"])
    monkeypatch.setattr(doctor, "_query", lambda *args: pytest.fail("offline connected"))
    assert main() == 0
    assert "secret" not in capsys.readouterr().out
    monkeypatch.setattr(sys, "argv", ["redis", "doctor", "--offline", "--check-manifests"])
    with pytest.raises(SystemExit) as error:
        main()
    assert error.value.code == 2


@pytest.mark.parametrize("mode", ["managed", "live", "unmanaged"])
def test_live_driver_and_discovery(uri, tmp_path, monkeypatch, mode):
    from adbc_driver_redis import _driver_path
    from adbc_driver_redis.manifest import install_manifest

    install_manifest(_driver_path(), directory=tmp_path)
    monkeypatch.setenv("ADBC_DRIVER_PATH", str(tmp_path))
    output = io.StringIO()
    assert doctor.diagnose(uri=uri, check_manifests=True, mode=mode, output=output) == 0, output.getvalue()
    assert f"({doctor.MODES[mode][0]})" in output.getvalue()
    assert output.getvalue().count("Redis transport: ") == 3
    result = output.getvalue()
    assert "SUPPORTED: RESP3, Redis Search (FT._LIST), maxmemory-policy noeviction" in result
    assert "Arrow transport commands (optional)" in result
    mode_checks = {
        "managed": "Managed table commands",
        "live": "Live HASH table commands",
        "unmanaged": "Unmanaged table commands",
    }
    assert mode_checks[mode] in result
    assert result.count("CLIENT SETINFO sent: LIB-NAME adbc-redis(") == 3
    assert result.count(f",{mode}), LIB-VER ") == 3


def test_ca_bundle_reaches_all_discovery_queries(installed, monkeypatch):
    calls = []
    monkeypatch.setattr(doctor, "_query", lambda *args, **kwargs: calls.append((args, kwargs)))
    assert doctor.diagnose(uri="rediss://host", ca_file="test-ca.pem", check_manifests=True, output=io.StringIO()) == 0
    assert len(calls) == 3
    assert all(kwargs == {"ca_file": "test-ca.pem"} for _, kwargs in calls)


@pytest.mark.parametrize("error", [
    "Flex requires plain NUMERIC fields: unsupported",
    "Flex mode does not support live tables",
])
def test_flex_hints_do_not_reject_flex(error):
    # Flex mode supports managed and unmanaged tables; only live tables are refused.
    hint = doctor.connection_hint(RuntimeError(error))
    assert "Flex is unsupported" not in hint
    assert "RAM database" not in hint


@pytest.mark.parametrize("mode,expected", [
    ("managed", {"adbc.redis.schema_ownership": "managed",
                 "adbc.redis.default_schema": "public",
                 "adbc.redis.live_tables": "false"}),
    ("live", {"adbc.redis.live_tables": "true"}),
    ("unmanaged", {
        "adbc.redis.foreign_indexes_mode": "unmanaged",
        "adbc.redis.foreign_indexes": "true",
        # Doctor must not register application indexes.
        "adbc.redis.foreign_indexes_discovery": "existing",
    }),
])
@pytest.mark.parametrize("driver", [None, "redis"])
def test_query_applies_mode_options(monkeypatch, mode, expected, driver):
    import adbc_driver_manager.dbapi as manager
    from adbc_driver_redis import dbapi

    seen = []

    class Stop(Exception):
        pass

    def connect(*args, db_kwargs, **kwargs):
        seen.append(db_kwargs)
        raise Stop

    monkeypatch.setattr(dbapi, "connect", connect)
    monkeypatch.setattr(manager, "connect", connect)
    with pytest.raises(Stop):
        doctor._query("redis://host", driver, mode=mode)
    options = {k: v for k, v in seen[0].items() if k not in ("uri", "adbc.redis.read_timeout", "adbc.redis.write_timeout")}
    assert options == expected


def test_mode_reaches_all_discovery_queries(installed, monkeypatch):
    calls = []
    monkeypatch.setattr(doctor, "_query", lambda *args, **kwargs: calls.append(kwargs))
    output = io.StringIO()
    assert doctor.diagnose(uri="redis://host", mode="unmanaged", check_manifests=True, output=output) == 0
    assert calls == [{"mode": "unmanaged"}] * 3
    assert "unmanaged registrations" in output.getvalue()


def test_unknown_mode_is_rejected(installed, monkeypatch):
    monkeypatch.setattr(doctor, "_query", lambda *args, **kwargs: pytest.fail("connected"))
    with pytest.raises(ValueError):
        doctor.diagnose(uri="redis://host", mode="shared", output=io.StringIO())


def test_cli_mode(installed, monkeypatch):
    from adbc_driver_redis.__main__ import main

    seen = []
    monkeypatch.setattr(doctor, "_query", lambda *args, **kwargs: seen.append(kwargs))
    monkeypatch.setenv("REDIS_URI", "redis://host")
    monkeypatch.setattr(sys, "argv", ["redis", "doctor", "--mode", "unmanaged"])
    assert main() == 0
    assert seen == [{"mode": "unmanaged"}]
    for argv in (["redis", "doctor", "--mode", "shared"], ["redis", "doctor", "--offline", "--mode", "live"]):
        monkeypatch.setattr(sys, "argv", argv)
        with pytest.raises(SystemExit) as error:
            main()
        assert error.value.code == 2


def test_cli_ca_bundle_requires_online_uri(monkeypatch):
    from adbc_driver_redis.__main__ import main

    monkeypatch.delenv("REDIS_URI", raising=False)
    monkeypatch.setattr(sys, "argv", ["redis", "doctor", "--ca-file", "test.pem"])
    with pytest.raises(SystemExit) as error:
        main()
    assert error.value.code == 2
