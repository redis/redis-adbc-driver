# Repeat the canonical SF 0.1 run

Use the [saved EC2 controller and method](../../ec2/README.md). Source is
`dd3fbd250505535aef617e840359c76d06d51542`, with canonical go-redis
`v9.24.2-0.20261208160805-fb01e370b508` and no replacement. Controller/script
hashes are in [scripts.json](scripts.json); actual runtime harness hashes are
retained in every suite's environment record.

1. Copy the public example configuration outside Git. Reverify company naming,
   owner/team policy and the current team allowlist; supply current approved
   subnet, security group, AMI and SSM profile. Never reuse stale resource IDs.
   The actual run created one tagged, task-owned security group with no inbound
   rules after finding the previous run's group had been deleted. Keep its ID
   privately and delete only that owned group after host cleanup.
2. Use a new private directory and results directory. The controller creates
   three separately owned hosts, one for each suite. Its configured six-hour
   shutdown fallback terminates the hosts; explicit cleanup remains required.
3. Run the following from the repository root with Python >=3.12 and AWS access.

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --config "$BENCH_PRIVATE/config.json" check-config
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --config "$BENCH_PRIVATE/config.json" provision
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" start
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --wait status
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --output "$STUDY_OUTPUT/current" collect
```

Collection refuses incomplete query records. Confirm each owned service exited
successfully and all four engine statuses and four validations are present per
query. Initial QPF/RAM verification is in `metadata.server`; the collector does
an independent fresh postflight readback and authenticated TLS/RESP3 probe.
No SF 1 or SF 10 is generated or tested.

On each completed host, copy the saved
[dependency receipt tool](../../ec2/dependency_proof.py) outside its clean
source checkout, set the actual paths privately, and capture its JSON output:

```sh
export GOMODCACHE="$BENCH_ROOT/go-mod-cache" GOCACHE="$BENCH_ROOT/go-cache"
python3 dependency_proof.py --repo "$BENCH_ROOT/source" \
  --library "$BENCH_ROOT/source/go/build/libadbc_driver_redis.so" \
  --go "$BENCH_ROOT/go/bin/go" \
  --revision dd3fbd250505535aef617e840359c76d06d51542 \
  --version v9.24.2-0.20261208160805-fb01e370b508
```

Save each receipt as `current/SUITE/dependency-proof.json`. Require its binary
hash to equal `metadata.driver_library.sha256`, the canonical module sum to be
`h1:LIjofh92g7OLYdPwbHTGvkNFcNXVyxZPzHVIGujFFaQ=`, and reader SHA-256 to be
`41a7e3a208a0cc70d0f4cd18d464396766849e5fb77079ed9aa2354ed70871ab`.
Retain raw operational receipts privately. The public tool exports no paths.

```sh
python3 benchmarks/olap-release/audit_ec2_results.py "$STUDY_OUTPUT/current" \
  --output "$STUDY_OUTPUT/evidence-audit.json"
python3 benchmarks/olap-release/historical_report.py \
  benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/changed \
  "$STUDY_OUTPUT/current" --output "$STUDY_OUTPUT"
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" terminate
```

Verify all three instances terminated and owned root volumes disappeared;
remove the task-owned security group if one was created. Retain cleanup/cost
receipts privately and publish only their sanitized summary. Scan artifacts for
actual credentials, license/key material, host paths and infrastructure IDs
before committing. Preserve all previous results and their original source and
dependency identities. These historical fresh-host comparisons do not isolate
one dependency change or establish statistical significance.
