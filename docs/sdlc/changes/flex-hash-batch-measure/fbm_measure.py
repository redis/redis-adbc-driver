#!/usr/bin/env python3
# Copyright (c) 2026 ADBC Drivers Contributors
# Licensed under the Apache License, Version 2.0.
"""Drives TestFlexHashBatchMeasure (go/flex_hash_batch_measure_integration_test.go).

Each run executes the prebuilt Linux test binary in a container that shares the
Flex fixture's network namespace (no published port), and records around it:
the shard's cumulative INFO counters, the fixture container's cgroup CPU, the
management API's Flex rates (sampled every 2 s) and the macOS host's vm_stat.

  fbm_measure.py OUT_DIR RUN [RUN...]    RUN = label:KEY=VALUE,KEY=VALUE...

Environment: FBM_CONTAINER (fixture container), FBM_SHARD (shard number),
FBM_API (management API base URL), FBM_BIN (directory holding redis.test),
FBM_CA (fixture CA file), FBM_URI (REDIS_URI inside the fixture's namespace).
"""
import json
import os
import re
import ssl
import subprocess
import sys
import threading
import time
import urllib.request
import base64

CONTAINER = os.environ.get("FBM_CONTAINER", "redis-adbc-flex-fbm")
SHARD = os.environ.get("FBM_SHARD", "1")
API = os.environ.get("FBM_API", "https://localhost:19543/v1")
AUTH = os.environ.get("FBM_API_AUTH", "admin@example.com:adbc-flex-test")
BIN = os.environ["FBM_BIN"]
CA = os.environ["FBM_CA"]
URI = os.environ["FBM_URI"]

INFO_KEYS = re.compile(r"^(used_cpu_|big_|ram_|prefetch_|io_|dels_flash|modify_new_flash|used_ram|used_memory$|used_memory_lua$|"
                       r"total_commands_processed|instantaneous|keyspace_|rocks_)")
API_KEYS = ["big_fetch_flash", "big_fetch_ram", "big_blocking_reads", "big_blocked_clients", "big_postponed_clients",
            "big_ram_dirty_evictions", "big_ram_clean_evictions", "bigstore_inst_avg_read_io_queue", "bigstore_io_reads",
            "bigstore_io_read_bytes", "bigstore_iops", "bigstore_objs_ram", "bigstore_objs_flash", "used_ram", "used_bigstore",
            "shard_cpu_user", "shard_cpu_system", "main_thread_cpu_user", "main_thread_cpu_system", "instantaneous_ops_per_sec"]


def sh(*args, check=True):
    return subprocess.run(args, check=check, capture_output=True, text=True).stdout


def shard_info():
    out = sh("docker", "exec", CONTAINER, "/opt/redislabs/bin/shard-cli", SHARD, "info", "all")
    info = {}
    for line in out.replace("\r", "").splitlines():
        k, sep, v = line.partition(":")
        if not sep or not INFO_KEYS.match(k):
            continue
        try:
            info[k] = float(v)
        except ValueError:
            pass
    return info


THREADS = """pid=$(pgrep -f "redis-%s.conf" | head -1); for t in /proc/$pid/task/*; do echo "$(cat $t/comm)|$(cut -d' ' -f14,15 $t/stat)"; done"""


def thread_cpu():
    """CPU seconds of the shard's threads, grouped by name (bigstore:N IO threads, speedb, Search workers, main)."""
    out = sh("docker", "exec", CONTAINER, "sh", "-c", THREADS % SHARD)
    groups = {}
    for line in out.splitlines():
        comm, _, ticks = line.partition("|")
        name = comm.split(":")[0].split("-")[0] if not comm.startswith("redis-server") else "main+redis"
        u, s = (int(x) for x in ticks.split())
        groups[name] = groups.get(name, 0) + (u + s) / 100
    return groups


def cgroup_cpu():
    out = sh("docker", "exec", CONTAINER, "cat", "/sys/fs/cgroup/cpu.stat")
    return {k: float(v) for k, v in (l.split() for l in out.splitlines() if l.strip())}


def vm_stat():
    out = sh("vm_stat")
    page = int(re.search(r"page size of (\d+)", out).group(1))
    vals = {}
    for line in out.splitlines()[1:]:
        k, _, v = line.partition(":")
        vals[k.strip().strip('"')] = int(v.strip().rstrip("."))
    return {"compressor_gib": vals["Pages stored in compressor"] * page / 2**30,
            "compressor_occupied_gib": vals["Pages occupied by compressor"] * page / 2**30,
            "free_gib": vals["Pages free"] * page / 2**30,
            "compressions": vals["Compressions"], "decompressions": vals["Decompressions"],
            "swapins": vals.get("Swapins", 0), "swapouts": vals.get("Swapouts", 0), "page": page}


def api_stats():
    ctx = ssl._create_unverified_context()
    req = urllib.request.Request(API + "/bdbs/stats/last/1?interval=1sec")
    req.add_header("Authorization", "Basic " + base64.b64encode(AUTH.encode()).decode())
    with urllib.request.urlopen(req, context=ctx, timeout=10) as r:
        v = next(iter(json.load(r).values()))
    return v


class Sampler(threading.Thread):
    def __init__(self):
        super().__init__(daemon=True)
        self.stop = threading.Event()
        self.samples = {}

    def run(self):
        while not self.stop.is_set():
            try:
                v = api_stats()
                self.samples[v.get("etime")] = {k: v.get(k) for k in API_KEYS}
            except Exception as e:  # sampling is best effort; the run's own result decides
                self.samples.setdefault("errors", []).append(str(e))
            self.stop.wait(2)

    def summary(self):
        rows = [v for k, v in self.samples.items() if k != "errors"]
        out = {"samples": len(rows)}
        for key in API_KEYS:
            xs = [r[key] for r in rows if isinstance(r.get(key), (int, float))]
            if xs:
                out[key] = {"mean": sum(xs) / len(xs), "max": max(xs)}
        return out


def run(out_dir, label, env):
    os.makedirs(out_dir, exist_ok=True)
    result_path = os.path.join(out_dir, label + ".json")
    args = ["docker", "run", "--rm", "--network", "container:" + CONTAINER,
            "-v", BIN + ":/fbm:ro", "-v", CA + ":/ca.pem:ro", "-v", out_dir + ":/out",
            "-e", "REDIS_URI=" + URI, "-e", "SSL_CERT_FILE=/ca.pem", "-e", "FBM_OUT=/out/" + label + ".json"]
    for k, v in env.items():
        args += ["-e", k + "=" + v]
    args += ["ubuntu:24.04", "/fbm/redis.test", "-test.run", "^TestFlexHashBatchMeasure$", "-test.count=1", "-test.v", "-test.timeout=4h"]
    pre_vm, pre_info, pre_cg, pre_th = vm_stat(), shard_info(), cgroup_cpu(), thread_cpu()
    sampler = Sampler()
    sampler.start()
    start = time.time()
    proc = subprocess.run(args, capture_output=True, text=True)
    wall = time.time() - start
    sampler.stop.set()
    sampler.join()
    post_info, post_cg, post_vm, post_th = shard_info(), cgroup_cpu(), vm_stat(), thread_cpu()
    with open(os.path.join(out_dir, label + ".log"), "w") as f:
        f.write(proc.stdout + proc.stderr)
    record = {"label": label, "env": env, "exit": proc.returncode, "container_wall_s": wall,
              "started": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(start))}
    try:
        with open(result_path) as f:
            record["result"] = json.load(f)
    except OSError:
        record["result"] = None
    gauges = ("used_ram", "used_memory", "instantaneous", "io_queue", "io_blocked", "io_ready", "io_postponed", "io_keys_waiting",
              "io_job_count", "big_inst_", "rocks_ram", "big_ram_eviction_pending", "big_flash_eviction_pending", "ram_keys_needed")
    record["shard_delta"] = {k: post_info[k] - pre_info.get(k, 0) for k in post_info
                             if not k.startswith(gauges) and not k.endswith("_ratio")}
    record["shard_after"] = {k: post_info[k] for k in post_info if k.startswith(("used_ram", "used_memory", "rocks_ram", "big_inst_"))}
    record["cgroup_cpu_s"] = (post_cg["usage_usec"] - pre_cg["usage_usec"]) / 1e6
    record["thread_cpu_s"] = {k: round(v - pre_th.get(k, 0), 2) for k, v in post_th.items() if v - pre_th.get(k, 0) > 0.005}
    page = pre_vm["page"]
    record["host"] = {"compressor_gib_start": pre_vm["compressor_gib"], "compressor_gib_end": post_vm["compressor_gib"],
                      "free_gib_start": pre_vm["free_gib"],
                      "compress_mib_s": (post_vm["compressions"] - pre_vm["compressions"]) * page / 2**20 / wall,
                      "decompress_mib_s": (post_vm["decompressions"] - pre_vm["decompressions"]) * page / 2**20 / wall,
                      "swapouts": post_vm["swapouts"] - pre_vm["swapouts"]}
    record["api"] = sampler.summary()
    with open(os.path.join(out_dir, "results.jsonl"), "a") as f:
        f.write(json.dumps(record) + "\n")
    r = record["result"] or {}
    d = record["shard_delta"]
    print(json.dumps({"label": label, "exit": proc.returncode, "seconds": r.get("seconds"), "rows": r.get("rows"),
                      "digest": r.get("digest"), "cpu_s": d.get("used_cpu_user", 0) + d.get("used_cpu_sys", 0),
                      "main_cpu_s": d.get("used_cpu_user_main_thread", 0) + d.get("used_cpu_sys_main_thread", 0),
                      "threads": record["thread_cpu_s"],
                      "io_reads": d.get("big_io_reads"), "flash_hits": d.get("ram_fetch_hit_ratio_flash"),
                      "probe_max_ms": (r.get("probe") or {}).get("max_ms"), "probe_p99_ms": (r.get("probe") or {}).get("p99_ms"),
                      "compressor_gib": round(pre_vm["compressor_gib"], 2)}), flush=True)
    return record


def main():
    out_dir = os.path.abspath(sys.argv[1])
    for spec in sys.argv[2:]:
        label, _, kv = spec.partition(":")
        env = dict(p.split("=", 1) for p in kv.split(",") if p)
        run(out_dir, label, env)


if __name__ == "__main__":
    main()
