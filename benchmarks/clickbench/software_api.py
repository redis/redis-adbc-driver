"""Read back a Redis Software database's settings through its management API.

ClickBench timings count only on Redis Software with active 4x QPF (six Search
workers, mnp routing, 32 connections) and noeviction. Flex storage also requires
Flex v2 with Search on disk: bigstore version 2 and search_on_bigstore. The
readback records what was verified; it never contains credentials.
"""
import base64
import json
import ssl
import urllib.request

ENVIRONMENT = {
    "api": "REDIS_SOFTWARE_API",
    "user": "REDIS_SOFTWARE_API_USER",
    "password": "REDIS_SOFTWARE_API_PASSWORD",
    "uid": "REDIS_SOFTWARE_BDB_UID",
}
FIELDS = ("status,version,redis_version,query_performance_factor,search,sched_policy,"
          "conns,eviction_policy,bigstore,bigstore_version,search_on_bigstore,memory_size,"
          "bigstore_ram_size,shards_count,replication,tls_mode,data_persistence,module_list")


def config_from_environment(environment):
    """Return the API settings, or raise naming every missing variable."""
    missing = [name for name in ENVIRONMENT.values() if not environment.get(name)]
    if missing:
        raise ValueError("Redis Software verification requires " + ", ".join(missing))
    config = {key: environment[name] for key, name in ENVIRONMENT.items()}
    if not config["api"].startswith("https://"):
        raise ValueError("REDIS_SOFTWARE_API must be an https:// management API URL")
    if not config["uid"].isdigit():
        raise ValueError("REDIS_SOFTWARE_BDB_UID must be a database uid")
    # The fixture's API certificate is verified like its database endpoint.
    config["cafile"] = environment.get("REDIS_SOFTWARE_API_CA") or environment.get("SSL_CERT_FILE")
    return config


def fetch(config, path, timeout=30):
    context = ssl.create_default_context(cafile=config.get("cafile"))
    request = urllib.request.Request(config["api"].rstrip("/") + path)
    token = base64.b64encode(f"{config['user']}:{config['password']}".encode()).decode()
    request.add_header("Authorization", "Basic " + token)
    with urllib.request.urlopen(request, timeout=timeout, context=context) as reply:
        return json.loads(reply.read())


def check(bdb, nodes, storage):
    """Raise listing every unmet requirement; otherwise return the readback."""
    if storage not in ("ram", "flex"):
        raise ValueError("Storage must be ram or flex")
    qpf = bdb.get("query_performance_factor") or {}
    search = bdb.get("search") or {}
    problems = []

    def require(condition, message):
        if not condition:
            problems.append(message)

    require(bdb.get("status") == "active", f"status is {bdb.get('status')!r}, not active")
    require(qpf.get("active") is True and qpf.get("scaling_factor") == 4,
            f"query_performance_factor is {qpf!r}, not active scaling factor 4")
    require(search.get("search-workers") == 6,
            f"search-workers is {search.get('search-workers')!r}, not 6")
    require(bdb.get("sched_policy") == "mnp", f"sched_policy is {bdb.get('sched_policy')!r}, not mnp")
    require(bdb.get("conns") == 32, f"conns is {bdb.get('conns')!r}, not 32")
    require(bdb.get("eviction_policy") == "noeviction",
            f"eviction_policy is {bdb.get('eviction_policy')!r}, not noeviction")
    require(bdb.get("tls_mode") == "enabled", f"tls_mode is {bdb.get('tls_mode')!r}, not enabled")
    if storage == "flex":
        require(bdb.get("bigstore") is True, "bigstore is not enabled")
        require(bdb.get("bigstore_version") == 2,
                f"bigstore_version is {bdb.get('bigstore_version')!r}, not 2 (Flex v2)")
        require(bdb.get("search_on_bigstore") is True,
                "search_on_bigstore is not enabled (Search indexes must be on disk)")
    else:
        require(not bdb.get("bigstore"), "bigstore is enabled for a RAM run")
    require(bool(nodes), "no cluster nodes were read back")
    if problems:
        raise ValueError("Redis Software database is not a valid ClickBench target: " + "; ".join(problems))
    modules = {m.get("module_name"): m.get("semantic_version")
               for m in bdb.get("module_list") or [] if m.get("module_name")}
    return {
        "distribution": "Redis Software",
        "software_versions": sorted({n.get("software_version") for n in nodes if n.get("software_version")}),
        "node_architectures": sorted({n.get("architecture") for n in nodes if n.get("architecture")}),
        "node_os_versions": sorted({n.get("os_version") for n in nodes if n.get("os_version")}),
        "database_version": bdb.get("version") or bdb.get("redis_version"),
        "modules": modules,
        "status": bdb["status"],
        "qpf": {"active": qpf["active"], "scaling_factor": qpf["scaling_factor"]},
        "search_workers": search["search-workers"],
        "sched_policy": bdb["sched_policy"],
        "conns": bdb["conns"],
        "eviction_policy": bdb["eviction_policy"],
        "tls_mode": bdb["tls_mode"],
        "shards_count": bdb.get("shards_count"),
        "replication": bdb.get("replication"),
        "data_persistence": bdb.get("data_persistence"),
        "memory_size": bdb.get("memory_size"),
        "bigstore": bool(bdb.get("bigstore")),
        "bigstore_version": bdb.get("bigstore_version"),
        "bigstore_ram_size": bdb.get("bigstore_ram_size"),
        "search_on_bigstore": bool(bdb.get("search_on_bigstore")),
    }


def verify(config, storage, fetcher=fetch):
    bdb = fetcher(config, f"/bdbs/{config['uid']}?fields={FIELDS}")
    nodes = fetcher(config, "/nodes")
    return check(bdb, nodes, storage)
