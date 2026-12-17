"""Build the follow-up comparison from validated operation journals."""
import argparse
import csv
import json
from pathlib import Path
import re
import statistics

parser = argparse.ArgumentParser()
parser.add_argument("capture", type=Path)
parser.add_argument("output", type=Path)
parser.add_argument("--partial", action="store_true")
args = parser.parse_args()
expected = {"baseline": 22, "writer": 12, "presence": 16}
digests = {}
cases = []
for phase, count in expected.items():
    for host in ("host_a", "host_b"):
        root = args.capture / phase / host
        journals = sorted(root.glob("*/operations.jsonl"))
        assert args.partial or len(journals) == count, (root, len(journals), count)
        for journal in journals:
            folder = journal.parent
            records = [json.loads(line) for line in journal.read_text().splitlines()]
            assert len(records) == 8, journal
            assert [r["iteration"] for r in records] == list(range(8))
            first = records[0]
            identity = ["mode", "stage", "rows", "indexed", "encoder"]
            assert all(all(r[k] == first[k] for k in identity) for r in records)
            assert all(r["validated"] and r["diagnostic_only"] and r["wall_seconds"] > 0 for r in records)
            digests.setdefault(first["rows"], set()).update(r["digest"] for r in records)
            route = json.loads((folder / "route.json").read_text())
            assert route["proxy_bypassed"] and route["direct_loopback_same_network_namespace"]
            policy = json.loads((folder / "policy-before.json").read_text())
            assert policy["management"]["query_performance_factor"] == {"active": True, "scaling_factor": 4}
            assert policy["native"]["appendonly"] == "yes" and policy["native"]["appendfsync"] == "always"
            before = json.loads((folder / "before-ready.json").read_text())
            after = json.loads((folder / "after.json").read_text())
            def calls(snapshot):
                return {command: int(n) for command, n in re.findall(
                    r"^cmdstat_([^:]+):calls=(\d+),", snapshot["info_commandstats"], re.M)}
            before_calls, after_calls = calls(before), calls(after)
            call_delta = {k: after_calls.get(k, 0) - before_calls.get(k, 0)
                          for k in sorted(set(before_calls) | set(after_calls))
                          if k.startswith("arrow.") or k in ("hgetall", "hmget", "hset", "exists", "ft.search")}
            if phase == "presence":
                if folder.name.startswith("presence-bench-presence-"):
                    assert call_delta.get("arrow.hmget.present", 0) > 0, folder
                    assert call_delta.get("arrow.hgetall", 0) == 0, folder
                else:
                    assert call_delta.get("arrow.hgetall", 0) == first["rows"] * len(records), folder
                    assert call_delta.get("arrow.hmget.present", 0) == 0, folder
            ticks = route["clock_ticks_per_second"]
            med = lambda name: statistics.median(r[name] for r in records[1:])
            row = dict(phase=phase, host=host, binary=folder.name.split("-")[2],
                       case=folder.name, **{k: first[k] for k in identity},
                       validated_operations=len(records), measured_operations=len(records)-1,
                       wall_ms=1000 * med("wall_seconds"),
                       rows_per_second=statistics.median(r["rows"] / r["wall_seconds"] for r in records[1:]),
                       client_cpu_ms=1000 * med("client_cpu_seconds"),
                       client_allocated_bytes=med("client_allocated_bytes"),
                       client_allocations=med("client_allocations"),
                       server_cpu_ms=1000 / ticks * statistics.median(
                           r["server_counters"]["user_ticks"] + r["server_counters"]["system_ticks"]
                           for r in records[1:]),
                       digest=first["digest"], sample_row_encoding=after["row_encoding"],
                       sample_row_memory=after["row_memory_bytes"],
                       command_delta_including_untimed_work=call_delta)
            for name in ("segment_load_commands", "segment_projection_commands",
                         "segment_projection_reply_bytes", "segment_memory_usage_bytes"):
                vals = [r[name] for r in records if name in r]
                if vals:
                    assert len(vals) == len(records) and all(v == vals[0] for v in vals)
                    row[name] = vals[0]
            cases.append(row)
assert cases and set(digests).issubset({1000,10000})
identity = {(r["phase"], r["host"], r["case"]) for r in cases}
assert len(identity) == len(cases)
assert all(len(d) == 1 for d in digests.values()), digests
assert args.partial or len(cases) == 2*sum(expected.values())
args.output.mkdir(parents=True, exist_ok=True)
(args.output/"summary.json").write_text(json.dumps(cases, indent=2, allow_nan=False)+"\n")
keys = list(dict.fromkeys(key for case in cases for key in case))
with (args.output/"summary.csv").open("w", newline="") as f:
    writer = csv.DictWriter(f, fieldnames=keys, lineterminator="\n")
    writer.writeheader()
    writer.writerows({k: json.dumps(v, sort_keys=True) if isinstance(v, (dict,list)) else v
                      for k,v in row.items()} for row in cases)
print(len(cases), "cases and", sum(r["validated_operations"] for r in cases), "validated operations")
