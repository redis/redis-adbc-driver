# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.
"""Run the same SQL corpus on Redis Software RAM and Flex using pgdiff."""

import argparse
import json
import os
import re
import sys
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, contextmanager
from itertools import repeat
from pathlib import Path
from urllib.parse import urlsplit

import adbc_driver_manager as adm
import adbc_driver_manager.dbapi as adbc
import redis

from run import (
    ROOT,
    arrow_type,
    arrow_values,
    ordered,
    parameter_sql,
    render_sql,
    signature,
    validate_sql,
    value,
    write_report,
)


def execute(conn, sql, params=None, *, update=False):
    """Capture Redis-native ADBC outcomes without PostgreSQL coercion policies."""
    validate_sql(sql)
    bindings = None
    if params is not None:
        sql, bindings = parameter_sql(sql, params, False)
    try:
        with conn.cursor() as cur:
            if update:
                cur.executemany(sql, None if bindings is None else [bindings])
                return {"affected": cur.rowcount}
            cur.execute(sql, bindings)
            table = cur.fetch_arrow_table()
            types = [arrow_type(f.type) for f in table.schema]
            columns = [arrow_values(c, f.type) for c, f in zip(table.columns, table.schema)]
            rows = zip(*columns) if columns else repeat((), table.num_rows)
            return {
                "types": types,
                "fields": [[f.name, str(f.type), f.nullable] for f in table.schema],
                "rows": [[value(v, t) for v, t in zip(row, types)] for row in rows],
            }
    except adbc.Error as exc:
        state = exc.sqlstate
        if isinstance(state, bytes):
            state = state.decode()
        state = state or None
        status = exc.status_code
        if status in (adm.AdbcStatusCode.TIMEOUT, adm.AdbcStatusCode.CANCELLED) or (
            state and state.startswith("08")
        ) or (status == adm.AdbcStatusCode.IO and not state):
            raise RuntimeError(f"ADBC infrastructure error: {exc}") from exc
        return {"sqlstate": state, "adbc_status": status.name, "message": str(exc)}


def comparable(outcome, keep_order):
    if "sqlstate" in outcome:
        return {k: outcome[k] for k in ("sqlstate", "adbc_status")}
    if "affected" in outcome:
        return outcome
    return {**signature(outcome, keep_order), "fields": outcome["fields"]}


def seed_value(item):
    if not isinstance(item, dict):
        return item
    return item["repeat"] * item["count"]


@contextmanager
def seed_source(client, schema, source):
    name = source["name"]
    if not re.fullmatch(r"[a-z][a-z0-9_]*", name):
        raise ValueError("source name must be a simple lowercase identifier")
    index = f"{schema}_{name}"
    prefix = f"{schema}:{name}:"
    series = source.get("series", 0)
    rows = source["rows"]
    keys = [prefix + str(i) for i in range(series)] + [prefix + k for k in rows]
    if len(keys) != len(set(keys)):
        raise ValueError("duplicate source keys")
    args = ["FT.CREATE", index, "ON", "HASH", "PREFIX", 1, prefix, "SKIPINITIALSCAN"]
    if "filter" in source:
        args += ["FILTER", source["filter"]]
    args += ["SCHEMA", *(item for field in source["fields"] for item in field)]
    client.execute_command(*args)
    try:
        for start in range(0, series, 256):
            with client.pipeline(transaction=False) as pipe:
                for i in range(start, min(start + 256, series)):
                    pipe.hset(prefix + str(i), "n", i)
                pipe.execute()
        for key, fields in rows.items():
            client.hset(prefix + key, mapping={k: seed_value(v) for k, v in fields.items()})
        expected = source.get("indexed_rows", len(keys))
        deadline = time.monotonic() + 30
        while client.execute_command("FT.SEARCH", index, "*", "LIMIT", 0, 0)[0] != expected:
            if time.monotonic() >= deadline:
                raise RuntimeError(f"source index did not reach its expected count of {expected}")
            time.sleep(0.05)
        yield index
    finally:
        try:
            client.execute_command("FT.DROPINDEX", index)
        finally:
            for start in range(0, len(keys), 256):
                with client.pipeline(transaction=False) as pipe:
                    for key in keys[start:start + 256]:
                        pipe.unlink(key)
                    pipe.execute()


def control(conn, sql):
    result = execute(conn, sql, update=True)
    if "sqlstate" in result:
        raise RuntimeError(f"fixture SQL failed: {sql}: {result['message']}")


def run_fixture(driver, uri, ca, flex, schema, corpus):
    """Each lane owns its connections and fixture. Only generated names are removed."""
    sources = corpus.get("sources", [])
    opts = {
        "uri": uri,
        "adbc.redis.flex": "auto",
        "adbc.redis.tls_ca_file": str(ca),
        "adbc.redis.partition_control_persistence": "guaranteed",
        "adbc.redis.schema_ownership": "managed",
        "adbc.redis.live_tables": "true" if corpus.get("live", False) else "false",
        "adbc.redis.foreign_indexes": "true" if sources else "false",
        "adbc.redis.foreign_indexes_mode": "unmanaged",
    }
    with ExitStack() as stack:
        indexes = []
        if sources:
            client = stack.enter_context(redis.Redis.from_url(
                uri, protocol=2, ssl_ca_certs=str(ca), ssl_check_hostname=True,
                socket_timeout=15, socket_connect_timeout=5,
            ))
            indexes = [stack.enter_context(seed_source(client, schema, s)) for s in sources]
        conn = stack.enter_context(adbc.connect(driver=str(driver), db_kwargs=opts, autocommit=True))
        if conn.adbc_connection.get_option("adbc.redis.flex") != ("true" if flex else "false"):
            raise RuntimeError("driver autodetection did not match this lane")
        control(conn, f'CREATE SCHEMA "{schema}"')
        stack.callback(control, conn, f'DROP SCHEMA IF EXISTS "{schema}" CASCADE')
        for index in indexes:
            stack.callback(control, conn, f'DROP TABLE IF EXISTS redis_foreign."{index}"')
        for sql in reversed(corpus.get("cleanup", [])):
            stack.callback(control, conn, render_sql(sql, schema, False))
        control(conn, f'SET search_path TO "{schema}", pg_catalog')
        control(conn, "SET TIME ZONE 'UTC'")
        for sql in corpus.get("setup", []):
            control(conn, render_sql(sql, schema, False))
        rows = []
        for case in corpus["cases"]:
            steps = case.get("steps", [case])
            rows.append([
                execute(conn, render_sql(step["sql"], schema, False),
                        params=step.get("params"), update=step.get("update", False))
                for step in steps
            ])
        return rows


def compare_case(case, ram, flex):
    outcomes = []
    for step, left, right in zip(case.get("steps", [case]), ram, flex, strict=True):
        keep_order = step.get("ordered", ordered(step["sql"]))
        same = comparable(left, keep_order) == comparable(right, keep_order)
        outcomes.append({
            **step, "status": "pass" if same else "fail",
            "ram": left, "flex": right,
        })
    return {"status": "pass" if all(o["status"] == "pass" for o in outcomes) else "fail",
            "outcomes": outcomes}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    suffix = {"darwin": "dylib", "win32": "dll"}.get(sys.platform, "so")
    parser.add_argument("--driver", type=Path, default=ROOT.parent / f"build/libadbc_driver_redis.{suffix}")
    parser.add_argument("--corpus", type=Path, default=ROOT / "flex-corpus")
    parser.add_argument("--filter", default="", help="only run corpus paths containing this string")
    parser.add_argument("--report", type=Path, default=ROOT.parent / "build/flexdiff-report.json")
    args = parser.parse_args()
    endpoints = []
    addresses = []
    for name in ("RAM", "FLEX"):
        uri = os.getenv(f"REDIS_{name}_URI", "")
        target = urlsplit(uri)
        ca = os.getenv(f"REDIS_{name}_CA_FILE", "")
        if target.scheme != "rediss" or not target.hostname or not target.username or not target.password or not ca:
            parser.error(f"set REDIS_{name}_URI and REDIS_{name}_CA_FILE from a verified Redis Software fixture")
        endpoints.append((uri, Path(ca).resolve()))
        addresses.append((target.hostname, target.port or 6379))
    if addresses[0] == addresses[1]:
        parser.error("RAM and Flex must use distinct endpoints")
    files = [p for p in sorted(args.corpus.rglob("*.json")) if args.filter in p.relative_to(args.corpus).as_posix()]
    if not files:
        parser.error("no matching corpus files")
    results, errors = [], []
    with ThreadPoolExecutor(max_workers=2) as pool:
        for path in files:
            file = path.relative_to(args.corpus).as_posix()
            try:
                corpus = json.loads(path.read_text())
                ids = [case["id"] for case in corpus["cases"]]
            except (OSError, ValueError, TypeError, KeyError) as exc:
                parser.error(f"{file}: {exc}")
            if not ids or len(ids) != len(set(ids)):
                parser.error(f"{file} requires unique case IDs")
            schema = "flexdiff_" + uuid.uuid4().hex
            tasks = [pool.submit(run_fixture, args.driver.resolve(), uri, ca, flex, schema, corpus)
                     for flex, (uri, ca) in zip((False, True), endpoints)]
            outcomes = []
            for lane, task in zip(("ram", "flex"), tasks):
                try:
                    outcomes.append(task.result())
                except Exception as exc:
                    message = str(exc)
                    for uri, _ in endpoints:
                        message = message.replace(uri, "<redis endpoint>")
                    errors.append({"file": file, "lane": lane, "error": message})
            if len(outcomes) != 2:
                continue
            for case, left, right in zip(corpus["cases"], *outcomes, strict=True):
                results.append({
                    "file": file, "area": corpus["area"], "tier": corpus.get("tier", "parity"),
                    "id": case["id"], **compare_case(case, left, right),
                })
    return write_report(args, {"reference": "Redis Software RAM", "candidate": "Redis Software Flex"}, results, errors)


if __name__ == "__main__":
    sys.exit(main())
