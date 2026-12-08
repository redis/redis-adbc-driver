#!/usr/bin/env python3
# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.
"""Long literal IN lists on a TAG-mirrored key column (#677).

load: creates `orders` (1,000,000 rows, ten Arrow appends) and `orders_s`
(100,000 rows, one append):
    orders(id BIGINT, cust BIGINT, amount BIGINT NOINDEX, note VARCHAR NOINDEX)
with cust = (id-1) % 250000 + 1 and amount = id * 37 % 100000, then waits
for background compaction to settle and prints each index's documents.

run: times `SELECT id, amount FROM <table> WHERE <column> IN (<n random keys>)`
(--column id, unique, or cust, 4 rows per key in orders), one warm-up and
--trials timed runs per size, each trial with its own seeded keys (the same
for every build). Every result is fully fetched and checked: exactly the
rows whose column is listed, each with its defined amount. After the timed runs,
one more run per size writes the driver's execution diagnostics (search
query prefix and length, Redis commands), untimed.

shapes: times other query shapes over `orders` with --sizes keys, once each
after a warm-up, checking every result: COUNT, SUM, a partitioned top-k
(ORDER BY amount, id LIMIT 10), ORDER BY id, GROUP BY, and cust lists with
and without an id range.

search: times raw FT.SEARCH unions on the largest mirrored index: the TAG
mirror union @__adbc_ktag_id:{k1|...} and, up to --numeric-max keys, the
NUMERIC point union, counting (LIMIT 0 0) and returning the keys
(NOCONTENT LIMIT 0 n).

The URI and CA come from REDIS_URI and SSL_CERT_FILE (go/build/test.env);
point REDIS_URI at the address the client reaches (inside the server
container's network namespace: localhost:12000). Every run and shapes record
carries the client OS, the driver version and --route, the network route.
"""

import argparse
import json
import os
import platform
import random
import statistics
import sys
import time
from urllib.parse import unquote, urlparse

ROWS = {"orders": 1_000_000, "orders_s": 100_000}


def amount(i):
    return i * 37 % 100_000


def connect(lib):
    import adbc_driver_manager.dbapi as dbapi

    return dbapi.connect(driver=lib, db_kwargs={"uri": os.environ["REDIS_URI"]}, autocommit=True)


def provenance(args, conn):
    return {"client_os": platform.platform(), "route": args.route, "driver_version": conn.adbc_get_info().get("driver_version")}


def raw_client():
    import redis

    u = urlparse(os.environ["REDIS_URI"])
    return redis.Redis(host=u.hostname, port=u.port, username=unquote(u.username or "default"),
                       password=unquote(u.password or ""), ssl=True, ssl_ca_certs=os.environ.get("SSL_CERT_FILE"),
                       protocol=3, socket_timeout=600)


def text(v):
    """A RESP3 reply with every bytes value and key decoded."""
    if isinstance(v, bytes):
        return v.decode(errors="replace")
    if isinstance(v, dict):
        return {text(k): text(x) for k, x in v.items()}
    if isinstance(v, (list, tuple)):
        return [text(x) for x in v]
    return v


def indexes(r):
    """Every index with a TAG mirror on id: its name, prefixes and documents."""
    out = []
    for name in text(r.execute_command("FT._LIST")):
        info = text(r.execute_command("FT.INFO", name))
        if isinstance(info, list):
            info = dict(zip(info[::2], info[1::2]))
        if "__adbc_ktag_id" not in json.dumps(info.get("attributes")):
            continue
        idef = info.get("index_definition")
        if isinstance(idef, list):
            idef = dict(zip(idef[::2], idef[1::2]))
        prefixes = (idef or {}).get("prefixes")
        out.append({"index": name, "num_docs": int(float(info.get("num_docs", 0))), "prefixes": prefixes})
    return sorted(out, key=lambda x: -x["num_docs"])


def settle(args):
    """Waits until the indexes stop changing, then prints them. Background
    compaction runs in a driver connection's worker, so with --lib a
    connection stays open, reading each table's row count every 10 s."""
    r = raw_client()
    conn = connect(args.lib) if args.lib else None
    last, stable = None, 0
    while stable < args.settle:
        if conn:
            cur = conn.cursor()
            for name in ROWS:
                cur.execute(f"SELECT COUNT(*) FROM {name}")
                cur.fetchall()
            cur.close()
        now = json.dumps(indexes(r))
        stable = stable + 10 if now == last else 0
        last = now
        time.sleep(10)
    if conn:
        conn.close()
    print(json.dumps(indexes(r), indent=1))


def load(args):
    import pyarrow as pa

    conn = connect(args.lib)
    cur = conn.cursor()
    for name, parts in (("orders", 10), ("orders_s", 1)):
        rows = ROWS[name]
        cur.execute(f"DROP TABLE IF EXISTS {name}")
        cur.execute(f"CREATE TABLE {name} (id BIGINT, cust BIGINT, amount BIGINT NOINDEX, note VARCHAR NOINDEX)")
        per = rows // parts
        for p in range(parts):
            ids = list(range(p * per + 1, (p + 1) * per + 1))
            tbl = pa.table({
                "id": pa.array(ids, pa.int64()),
                "cust": pa.array([(i - 1) % 250_000 + 1 for i in ids], pa.int64()),
                "amount": pa.array([amount(i) for i in ids], pa.int64()),
                "note": pa.array([f"n{i}" for i in ids], pa.string()),
            })
            start = time.perf_counter()
            cur.adbc_ingest(name, tbl, mode="append")
            print(f"{name}: appended {per} rows in {time.perf_counter() - start:.1f} s", flush=True)
    conn.close()
    settle(args)


def keys_for(args, n, trial):
    """The trial's keys: ids, or cust values (each in rows/250000 rows)."""
    domain = ROWS[args.table] if args.column == "id" else min(ROWS[args.table], 250_000)
    return random.Random(f"{args.seed}:{args.table}:{args.column}:{n}:{trial}".replace(":id:", ":")).sample(range(1, domain + 1), n)


def check(args, tbl, keys):
    """Exactly the rows whose column is one of keys, with their amounts."""
    ids = tbl.column("id").to_pylist()
    amounts = tbl.column("amount").to_pylist()
    if any(a != amount(i) for i, a in zip(ids, amounts)) or len(set(ids)) != len(ids):
        return False
    if args.column == "id":
        return set(ids) == set(keys)
    rows, want = ROWS[args.table], set(keys)
    expected = {i for k in want for i in range(k, rows + 1, 250_000)}
    return set(ids) == expected


def run(args):
    conn = connect(args.lib)
    cur = conn.cursor()
    out = open(args.out, "a")
    prov = provenance(args, conn)
    select = f"SELECT id, amount FROM {args.table} WHERE {args.column} IN "
    for n in [int(s) for s in args.sizes.split(",")]:
        times, rows = [], None
        for trial in range(-args.warmup, args.trials):
            keys = keys_for(args, n, trial)
            sql = select + f"({', '.join(map(str, keys))})"
            start = time.perf_counter()
            cur.execute(sql)
            tbl = cur.fetch_arrow_table()
            elapsed = time.perf_counter() - start
            if not check(args, tbl, keys):
                sys.exit(f"{args.label} {args.table} {args.column} n={n} trial={trial}: wrong result ({tbl.num_rows} rows)")
            rows = tbl.num_rows
            if trial >= 0:
                times.append(elapsed)
        diag = {}
        if args.diag_dir:
            os.makedirs(args.diag_dir, exist_ok=True)
            path = os.path.join(args.diag_dir, f"{args.label}-{args.table}-{args.column}-{n}.execution.json")
            keys = keys_for(args, n, 0)
            cur.adbc_statement.set_options(**{"adbc.redis.execution_diagnostics_file": path})
            cur.execute(select + f"({', '.join(map(str, keys))})")
            cur.fetch_arrow_table()
            cur.adbc_statement.set_options(**{"adbc.redis.execution_diagnostics_file": ""})
            with open(path) as f:
                d = json.load(f)
            q = (d.get("plan") or {}).get("search_query") or ""
            diag = {"search_query_prefix": q[:40], "search_query_bytes": len(q), "redis_commands": d.get("redis_commands"),
                    "redis_hmget_commands": d.get("redis_hmget_commands"), "processed_rows": d.get("processed_rows"),
                    "execute_elapsed_s": d.get("execute_elapsed_seconds"), "phase": d.get("phase")}
        rec = {"label": args.label, "table": args.table, "column": args.column, "keys": n, "rows": rows, "times_s": times,
               "median_s": statistics.median(times), "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), **diag, **prov}
        print(json.dumps(rec), flush=True)
        out.write(json.dumps(rec) + "\n")
        out.flush()
    conn.close()


def shapes(args):
    conn = connect(args.lib)
    cur = conn.cursor()
    out = open(args.out, "a")
    prov = provenance(args, conn)
    for n in [int(s) for s in args.sizes.split(",")]:
        ids = random.Random(f"{args.seed}:shapes:{n}").sample(range(1, 1_000_001), n)
        custs = random.Random(f"{args.seed}:shapes-cust:{n}").sample(range(1, 250_001), n)
        il, cl = ", ".join(map(str, ids)), ", ".join(map(str, custs))
        crows = [i for c in custs for i in range(c, 1_000_001, 250_000)]
        cases = {
            "count": (f"SELECT COUNT(*) FROM orders WHERE id IN ({il})", [(n,)]),
            "sum": (f"SELECT SUM(amount) FROM orders WHERE id IN ({il})", [(sum(map(amount, ids)),)]),
            "topk_amount": (f"SELECT id FROM orders WHERE id IN ({il}) ORDER BY amount, id LIMIT 10",
                            [(i,) for i in sorted(ids, key=lambda i: (amount(i), i))[:10]]),
            "order_id": (f"SELECT id FROM orders WHERE id IN ({il}) ORDER BY id", [(i,) for i in sorted(ids)]),
            "group": (f"SELECT amount % 7 AS g, COUNT(*) FROM orders WHERE id IN ({il}) GROUP BY 1 ORDER BY 1",
                      sorted((g, c) for g, c in {g: sum(1 for i in ids if amount(i) % 7 == g) for g in range(7)}.items() if c)),
            "cust_count": (f"SELECT COUNT(*) FROM orders WHERE cust IN ({cl})", [(len(crows),)]),
            "cust_id_select": (f"SELECT id FROM orders WHERE cust IN ({cl}) AND id <= 900000 ORDER BY id",
                               [(i,) for i in sorted(i for i in crows if i <= 900000)]),
        }
        for name, (sql, want) in cases.items():
            times = []
            for trial in range(-args.warmup, 1):
                start = time.perf_counter()
                cur.execute(sql)
                got = [tuple(r) for r in cur.fetchall()]
                elapsed = time.perf_counter() - start
                if got != [tuple(w) for w in want]:
                    sys.exit(f"{args.label} {name} n={n}: wrong result ({len(got)} rows)")
                if trial >= 0:
                    times.append(elapsed)
            rec = {"label": args.label, "shape": name, "keys": n, "times_s": times, "median_s": statistics.median(times),
                   "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), **prov}
            print(json.dumps(rec), flush=True)
            out.write(json.dumps(rec) + "\n")
            out.flush()
    conn.close()


def search(args):
    r = raw_client()
    top = indexes(r)[0]
    index = top["index"]
    out = open(args.out, "a")
    for n in [int(s) for s in args.sizes.split(",")]:
        keys = sorted(random.Random(f"{args.seed}:search:{n}").sample(range(1, 1_000_001), n))
        forms = {"tag": "@__adbc_ktag_id:{" + "|".join(map(str, keys)) + "}"}
        if n <= args.numeric_max:
            forms["numeric"] = "(" + " | ".join(f"@id:[{k} {k}]" for k in keys) + ")"
        for form, q in forms.items():
            for limit in (0, n):
                times, total = [], None
                for trial in range(-1, args.trials):
                    start = time.perf_counter()
                    reply = r.execute_command("FT.SEARCH", index, q, "NOCONTENT", "LIMIT", 0, limit, "TIMEOUT", 0, "DIALECT", 2)
                    elapsed = time.perf_counter() - start
                    if isinstance(reply, dict):
                        got = reply.get(b"total_results", reply.get("total_results"))
                        warn = reply.get(b"warning", reply.get("warning"))
                    else:
                        got, warn = reply[0], None
                    if warn:
                        sys.exit(f"warning for {form} n={n}: {warn}")
                    if total is not None and got != total:
                        sys.exit(f"{form} n={n}: total changed {total} -> {got}")
                    total = got
                    if trial >= 0:
                        times.append(elapsed)
                rec = {"index": index, "num_docs": top["num_docs"], "form": form, "keys": n, "limit": limit,
                       "query_bytes": len(q), "total": total, "median_s": statistics.median(times), "times_s": times}
                print(json.dumps(rec), flush=True)
                out.write(json.dumps(rec) + "\n")
                out.flush()


def env(args):
    import adbc_driver_manager
    import pyarrow

    rec = {"client_os": platform.platform(), "python": platform.python_version(), "pyarrow": pyarrow.__version__,
           "adbc_driver_manager": adbc_driver_manager.__version__, "uri_host": urlparse(os.environ["REDIS_URI"]).netloc.split("@")[-1],
           "cpu_affinity": sorted(os.sched_getaffinity(0)) if hasattr(os, "sched_getaffinity") else None}
    if args.lib:
        conn = connect(args.lib)
        rec["driver_version"] = conn.adbc_get_info().get("driver_version")
        conn.close()
    print(json.dumps(rec))


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    for name in ("load", "settle", "run", "shapes", "search", "env"):
        s = sub.add_parser(name)
        s.add_argument("--lib")
        s.add_argument("--seed", default="677")
        s.add_argument("--out", default="results.jsonl")
        s.add_argument("--trials", type=int, default=5)
        s.add_argument("--warmup", type=int, default=1)
        s.add_argument("--sizes", default="1000,2000,4000,10000")
        s.add_argument("--table", default="orders", choices=sorted(ROWS))
        s.add_argument("--column", default="id", choices=("id", "cust"))
        s.add_argument("--label", default="")
        s.add_argument("--diag-dir")
        s.add_argument("--settle", type=int, default=60, help="load: seconds the indexes must stay unchanged")
        s.add_argument("--numeric-max", type=int, default=4000)
        s.add_argument("--route", default=os.environ.get("BENCH_ROUTE", "unrecorded"), help="the client's network route")
    args = p.parse_args()
    {"load": load, "settle": settle, "run": run, "shapes": shapes, "search": search, "env": env}[args.cmd](args)


if __name__ == "__main__":
    main()
