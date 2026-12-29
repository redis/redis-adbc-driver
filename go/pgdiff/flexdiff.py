# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.
"""Run the same SQL corpus on Redis Software RAM and Flex using pgdiff."""

import argparse
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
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


# MOD-22441 is a direct server argument-admission error, even when an older
# driver reports IO without SQLSTATE. Keep it in the SQL result so the next
# step can check whether the rejected mutation changed the row.
LUA_ARGUMENT_REFUSAL = re.compile(
    r": ERR Error running script adbc_[a-f0-9]+_[a-f0-9]+: keys and arguments would exceed Lua memory limit$"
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
        unexplained_io = status == adm.AdbcStatusCode.IO and not state and not LUA_ARGUMENT_REFUSAL.search(str(exc))
        if status in (adm.AdbcStatusCode.TIMEOUT, adm.AdbcStatusCode.CANCELLED) or (
            state and state.startswith("08")
        ) or unexplained_io:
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
    if corpus.get("rename_rekey", False):
        opts["adbc.redis.rename_rekey"] = "true"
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
        def configure(session):
            control(session, f'SET search_path TO "{schema}", pg_catalog')
            control(session, "SET TIME ZONE 'UTC'")
            if corpus.get("pgdiff"):
                control(session, "SET datestyle = 'ISO, MDY'")
                control(session, "SET intervalstyle = 'postgres'")

        configure(conn)
        for sql in corpus.get("setup", []):
            control(conn, render_sql(sql, schema, False))
        rows = []
        with ExitStack() as named:
            sessions = {"default": conn}
            try:
                for case in corpus["cases"]:
                    outcomes = []
                    for step in case.get("steps", [case]):
                        label = step.get("connection", "default")
                        if label not in sessions:
                            session = named.enter_context(adbc.connect(
                                driver=str(driver), db_kwargs=opts, autocommit=True,
                            ))
                            configure(session)
                            sessions[label] = session
                        outcomes.append(execute(
                            sessions[label], render_sql(step["sql"], schema, False),
                            params=step.get("params"), update=step.get("update", False),
                        ))
                    rows.append(outcomes)
                    if corpus.get("pgdiff") and "steps" in case:
                        for session in sessions.values():
                            execute(session, "ROLLBACK", update=True)
            finally:
                if corpus.get("pgdiff") or len(sessions) > 1:
                    for session in sessions.values():
                        execute(session, "ROLLBACK", update=True)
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


def corpus_cases(corpus):
    cases = list(corpus.get("cases", []))
    if matrix := corpus.get("probe_matrix"):
        queries, predicates = matrix["queries"], matrix["predicates"]
        if not queries or not predicates:
            raise ValueError("probe_matrix requires queries and predicates")
        for query_id, template in queries.items():
            if "{{predicate}}" not in template:
                raise ValueError(f"probe query {query_id} is missing {{{{predicate}}}}")
            for predicate_id, predicate in predicates.items():
                cases.append({"id": f"{query_id}-{predicate_id}",
                              "sql": template.replace("{{predicate}}", predicate)})
    ids = [case["id"] for case in cases]
    if not ids or len(ids) != len(set(ids)):
        raise ValueError("requires unique case IDs")
    return cases


def run_corpus(driver, fixtures, endpoints):
    results, errors = [], []
    with ThreadPoolExecutor(max_workers=2) as pool:
        for i, (file, schema, corpus) in enumerate(fixtures, 1):
            if len(fixtures) > 20 and (i == 1 or i % 20 == 0):
                print(f"Running fixture {i}/{len(fixtures)}: {file}", flush=True)
            tasks = [pool.submit(run_fixture, driver, uri, ca, flex, schema, corpus)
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
    return results, errors


def transitions(baseline, candidate):
    prior = {(r["file"], r["id"]): r for r in baseline}
    report = {kind: [] for kind in ("fixed", "regressed", "still_different", "ram_changed")}
    for result in candidate:
        key = result["file"], result["id"]
        old = prior.get(key)
        if old is None:
            continue  # A lane had an infrastructure error.
        label = ":".join(key)
        ram = compare_case({"steps": result["outcomes"]},
                           [o["ram"] for o in old["outcomes"]],
                           [o["ram"] for o in result["outcomes"]])
        if ram["status"] != "pass":
            report["ram_changed"].append(label)
        if result["status"] == "fail":
            report["regressed" if old["status"] == "pass" else "still_different"].append(label)
        elif old["status"] == "fail" and ram["status"] == "pass":
            report["fixed"].append(label)
    return report


def build_baseline(ref, workdir, library_name):
    repo = ROOT.parent.parent
    sha = subprocess.check_output(
        ["git", "rev-parse", "--verify", "--end-of-options", f"{ref}^{{commit}}"],
        cwd=repo, text=True,
    ).strip()
    with tempfile.TemporaryFile() as archive:
        subprocess.run(["git", "archive", sha], cwd=repo, stdout=archive, check=True)
        archive.seek(0)
        with tarfile.open(fileobj=archive, mode="r:") as files:
            files.extractall(workdir, filter="data")
    print(f"Building baseline {sha}", flush=True)
    subprocess.run(["make", "-C", str(workdir / "go"), "build"], check=True)
    return workdir / "go" / "build" / library_name, sha


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    suffix = {"darwin": "dylib", "win32": "dll"}.get(sys.platform, "so")
    library_name = f"libadbc_driver_redis.{suffix}"
    parser.add_argument("--driver", type=Path, default=ROOT.parent / "build" / library_name)
    baseline_args = parser.add_mutually_exclusive_group()
    baseline_args.add_argument("--baseline-driver", type=Path, help="compare against an existing driver library")
    baseline_args.add_argument("--baseline-ref", help="build and compare against a local Git ref")
    parser.add_argument("--corpus", type=Path, default=ROOT / "flex-corpus")
    parser.add_argument("--include-pgdiff", action="store_true",
                        help="also run the checked-in pgdiff SQL corpus on both Redis backends")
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
    roots = [(args.corpus, "")]
    if args.include_pgdiff:
        roots.append((ROOT / "corpus", "pgdiff/"))
    fixtures = []
    for root, prefix in roots:
        for path in sorted(root.rglob("*.json")):
            file = prefix + path.relative_to(root).as_posix()
            if args.filter not in file:
                continue
            try:
                corpus = json.loads(path.read_text())
                corpus["cases"] = corpus_cases(corpus)
                corpus["pgdiff"] = bool(prefix)
            except (OSError, ValueError, TypeError, KeyError) as exc:
                parser.error(f"{file}: {exc}")
            fixtures.append((file, "flexdiff_" + uuid.uuid4().hex, corpus))
    if not fixtures:
        parser.error("no matching corpus files")

    metadata = {"reference": "Redis Software RAM", "candidate": "Redis Software Flex"}
    baseline_status = 0
    prior = None
    if args.baseline_ref or args.baseline_driver:
        with ExitStack() as stack:
            if args.baseline_ref:
                workdir = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="flexdiff-baseline-")))
                try:
                    baseline_driver, label = build_baseline(args.baseline_ref, workdir, library_name)
                except (OSError, subprocess.CalledProcessError, tarfile.TarError) as exc:
                    parser.error(f"baseline build failed: {exc}")
            else:
                baseline_driver = args.baseline_driver.resolve()
                label = baseline_driver.name
            print(f"Baseline driver {label}", flush=True)
            prior, baseline_errors = run_corpus(baseline_driver, fixtures, endpoints)
            baseline_report = args.report.with_stem(args.report.stem + "-baseline")
            baseline_status = write_report(argparse.Namespace(report=baseline_report),
                                           {**metadata, "driver": label}, prior, baseline_errors)
            metadata["baseline_report"] = str(baseline_report)
    results, errors = run_corpus(args.driver.resolve(), fixtures, endpoints)
    ram_changed = False
    if prior is not None:
        metadata["transitions"] = changes = transitions(prior, results)
        ram_changed = bool(changes["ram_changed"])
        for kind, cases in changes.items():
            print(f"{kind.replace('_', ' ')} ({len(cases)}): {', '.join(cases)}")
    metadata["shared_sql_error_cases"] = sum(
        any(o["status"] == "pass" and "sqlstate" in o["ram"] for o in r["outcomes"])
        for r in results
    )
    print(f"Cases with a matching SQL error: {metadata['shared_sql_error_cases']}")
    status = write_report(args, metadata, results, errors)
    return max(status, int(ram_changed), 2 if baseline_status == 2 else 0)


if __name__ == "__main__":
    sys.exit(main())
