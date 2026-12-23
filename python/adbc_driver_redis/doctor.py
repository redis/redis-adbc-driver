"""Installation diagnostics. Never echo a URI or raw native-driver exception."""

import ctypes
import importlib.metadata
import json
import platform
import sys

from . import _driver_path

# Table ownership mode -> (label, the connection options that mode's users set).
# Unmanaged discovery is "existing": doctor must not register application indexes.
MODES = {
    "managed": ("managed tables", {
        "adbc.redis.schema_ownership": "managed",
        "adbc.redis.default_schema": "public",
        "adbc.redis.live_tables": "false",
    }),
    "live": ("live HASH tables", {"adbc.redis.live_tables": "true"}),
    "unmanaged": ("unmanaged registrations", {
        "adbc.redis.foreign_indexes_mode": "unmanaged",
        "adbc.redis.foreign_indexes": "true",
        "adbc.redis.foreign_indexes_discovery": "existing",
    }),
}


def connection_hint(error):
    # Errors may include credentials, URI query values or server-provided text.
    # Classify privately and emit only our own fixed messages.
    message = str(error).lower()
    if any(word in message for word in ("wrongpass", "noauth", "authentication")):
        return "Authentication failed. Check the Redis ACL username and password in REDIS_URI."
    if "cluster|shards" in message or "cluster|slots" in message:
        return "Redis denied the Cluster API topology commands. Cluster API clients need +cluster|shards +cluster|slots +command in the Redis ACL."
    if "noperm" in message or "permission" in message:
        return "Redis denied a command. Check the ACL permissions in the server requirements guide."
    if any(word in message for word in ("certificate", "tls", "x509")):
        return "TLS failed. Use rediss:// with the correct hostname and trusted CA certificates."
    if "flex mode does not support live" in message:
        return "Flex mode does not support live HASH tables. Use managed tables or unmanaged registrations (doctor --mode managed or --mode unmanaged)."
    if "flex" in message:
        return "Flex mode setup failed. It needs Redis Flex v2 with Search on disk; older Flex builds are unsupported. See the Redis Flex guide for requirements."
    if "without existing search indexes" in message:
        return "This database has Search indexes but no driver catalog, so managed setup refused it. For application HASHes, rerun with --mode unmanaged, or --mode live outside Flex mode."
    if "noeviction" in message:
        return "The database's eviction policy must be noeviction (maxmemory-policy noeviction on every primary). Redis Cloud databases start with volatile-lru: change the data eviction policy in the database configuration."
    if "redis_live already exists as a managed schema" in message:
        return "A managed schema named redis_live, created by a driver before v0.0.30, blocks live HASH tables. Copy its tables to another schema, then run DROP SCHEMA redis_live CASCADE on a connection without live tables. See the live HASH tables guide."
    if "search" in message or "ft._list" in message:
        return "Search is unavailable. Enable the Query Engine and allow FT._LIST in the Redis ACL."
    if any(word in message for word in ("timeout", "timed out", "deadline")):
        return "Connection timed out. Check the endpoint, port, network access and server availability."
    return "Connection/query failed. Check REDIS_URI, network access, server requirements and ACL permissions."


def _query(uri, driver=None, *, ca_file=None, mode="live"):
    from adbc_driver_manager import Error

    from . import dbapi

    options = {"adbc.redis.read_timeout": "5s", "adbc.redis.write_timeout": "5s", **MODES[mode][1]}
    if ca_file is not None:
        options["adbc.redis.tls_ca_file"] = str(ca_file)
    if driver is None:
        connection = dbapi.connect(uri, db_kwargs=options)
    else:
        import adbc_driver_manager.dbapi as manager

        connection = manager.connect(
            driver=driver, db_kwargs={**options, "uri": uri}, autocommit=True
        )
    with connection as conn, conn.cursor() as cursor:
        cursor.execute("SELECT 1 AS one")
        if cursor.fetchall() != [(1,)]:
            raise ValueError("Unexpected SELECT 1 result")
        native = conn.adbc_connection
        try:
            backend = native.get_option("adbc.redis.backend")
        except Error:
            backend = None
        try:
            identity = json.loads(native.get_option("adbc.redis.client_setinfo"))
        except (Error, ValueError):
            identity = None
        return backend, identity


def diagnose(*, uri=None, check_manifests=False, ca_file=None, mode="live", output=None):
    if mode not in MODES:
        raise ValueError(f"mode must be one of {', '.join(MODES)}")
    output = output or sys.stdout

    def report(status, message):
        print(f"{status}: {message}", file=output)

    def report_connection(details, prefix=""):
        backend, identity = details or (None, None)
        transport = {"arrow": "Arrow", "native": "go-redis"}.get(backend, "unavailable")
        report("INFO", f"{prefix}Redis transport: {transport}.")
        identity = identity if isinstance(identity, dict) else {}
        name, version = identity.get("lib_name"), identity.get("lib_version")
        if all(
            isinstance(value, str) and value and all("!" <= char <= "~" for char in value)
            for value in (name, version)
        ):
            report("INFO", f"{prefix}CLIENT SETINFO sent: LIB-NAME {name}, LIB-VER {version}.")
        else:
            report("INFO", f"{prefix}CLIENT SETINFO details unavailable from this driver.")

    system, machine = sys.platform, platform.machine().lower()
    if (system == "linux" and machine in ("x86_64", "amd64", "aarch64", "arm64")) or (
        system == "darwin" and machine == "arm64"
    ):
        report("INFO", "Wheel target recognized; native loading below checks runtime compatibility.")
    else:
        report("WARN", "No published wheel for this platform. Use a supported platform or a source-built REDIS_ADBC_LIBRARY.")
    for name in ("adbc-driver-redis", "adbc-driver-manager"):
        try:
            report("OK", f"{name} {importlib.metadata.version(name)} installed.")
        except importlib.metadata.PackageNotFoundError:
            report("WARN", f"{name} package metadata missing (possible source checkout).")
    try:
        library = ctypes.CDLL(_driver_path())
        library.AdbcDriverInit
    except Exception:
        report("FAIL", "Native library missing or unloadable. Check or unset REDIS_ADBC_LIBRARY, then reinstall a matching platform wheel: python -m pip install --force-reinstall 'adbc-driver-redis[dbapi]'; for source builds set REDIS_ADBC_LIBRARY to a valid library.")
        return 1
    report("OK", "Native library loads and exports AdbcDriverInit.")
    try:
        from . import dbapi  # noqa: F401
    except ImportError:
        report("FAIL", "DB-API dependencies missing. Run: python -m pip install 'adbc-driver-redis[dbapi]'")
        return 1
    report("OK", "DB-API dependencies available.")
    if uri is None:
        report("SKIP", "Connection and manifest discovery not tested. Set REDIS_URI and rerun doctor --check-manifests.")
        return 0
    query_options = {"ca_file": ca_file} if ca_file is not None else {}
    if mode != "live":
        query_options["mode"] = mode
    try:
        details = _query(uri, **query_options)
    except Exception as error:
        report("FAIL", connection_hint(error))
        return 1
    report("OK", f"Connected ({MODES[mode][0]}); driver Search checks and SELECT 1 passed. TLS verification follows the supplied URI.")
    report_connection(details)
    if check_manifests:
        failed = False
        for driver in ("redis", "rediss"):
            try:
                details = _query(uri, driver, **query_options)
            except Exception:
                report("FAIL", f"{driver} discovery/query failed. Run: python -m adbc_driver_redis install-manifest --user; use --venv for environment-scoped clients, or set ADBC_DRIVER_PATH for a custom manifest directory. Retry after correcting discovery or connection settings.")
                failed = True
            else:
                report("OK", f"driver='{driver}' discovery and SELECT 1 passed.")
                report_connection(details, f"driver='{driver}' ")
        return int(failed)
    report("SKIP", "Manifest discovery not tested. Add --check-manifests if your tool loads driver='redis'.")
    return 0
