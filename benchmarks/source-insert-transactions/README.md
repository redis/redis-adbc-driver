# Driver source insert transaction benchmark

Compile the identical Go profile test against parent `3538ccb4` and the candidate
production patch. Keep both binaries and their SHA-256 hashes. The profile is
[the Go test](../../go/source_insert_transaction_profile_test.go); it invokes the
public ADBC live-table statement API, rather than a raw HSET microbenchmark.

On a task-exclusive Software fixture prepared with
[`make -C go redis-up`](../../go/Makefile), verify effective active 4× QPF,
noeviction, TLS, shard layout and physical AOF policy. The controller requires
an explicit `--confirm-exclusive-fixture`: it clears that fixture between trials.
Use private config/CA/container receipts compatible with
[the earlier fixture preparer](../copy-hset/prepare.sh). Keep those records,
credentials, ownership policy and infrastructure identifiers outside Git.

Run `run.py --root <private-root> --confirm-exclusive-fixture` with native Redis
client dependencies from [requirements](../copy-hset/requirements.txt).
Place the two binaries at `baseline-tests` and `candidate-tests` in that root.
Run the client on Linux CPUs 4–7 / 4 GiB against a Software container on CPUs
0–3 / 16 GiB, using hostname-verified TLS over loopback's Docker published port.
One warmup plus seven measurements per cell alternate parent/candidate in a
reproducible randomized schedule. Each invocation also inserts one untimed row
to warm the execution pool. Three/105 public fields plus the virtual `__key`, shared-tag/untagged inputs,
and AOF-every-write/persistence-disabled phases isolate the changed path and
important controls. All public fields are indexed before loading. Persisted
trial JSON is updated after each sample; a finally block restores AOF every write.

Timing covers `ExecuteUpdate` on an already bound Arrow batch, including driver
conversion, metadata checks, transfer and acknowledgments. It excludes input
construction, binding, setup and independent validation of all stored fields.
It does not additionally wait for Search catch-up. The fixture has 10,000 rows,
49 integers / 56 strings when wide, or two integers / one string when narrow.
Exact integers exceed 2^53. This fixture differs from the earlier 105-column
COPY comparison; do not compare absolute times across campaigns as a speedup.

After collection, use `report.py <result-directory>` to audit the complete
96-trial matrix. Retain failed operational attempts privately. Terminate the
owned host and verify its root volume is deleted; do not modify shared resources.

The candidate automatically enables this optimization in the existing default
`fastest` profile. Both benchmark arms select that same profile. `standard`
retains ordinary pipelines. No separate transaction-batching option is added.
