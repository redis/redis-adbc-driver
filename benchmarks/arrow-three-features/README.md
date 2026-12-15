# Arrow module and driver comparison

The [December 15 merged-head rerun](results/2026-12-15-merged/README.md) uses
pulled driver `05ba0eb` and module `91af367`, two fresh task-exclusive EC2 hosts
and verified active 4× QPF. It retains all 360 trials, exact-source manifests,
loaded-library checks, two-host same-module controls and cleanup receipts.
`merged_run.py` executes that matrix; `merged_report.py <results-directory>`
audits its archived journals and regenerates the summary with standard-library
Python. The controller requires the exclusive fixture and frozen baseline
described in the result report. All feature paths are
selected automatically by `fastest` on eligible inputs.

## Historical development experiment — December 14

Compare the current driver (including automatic source transaction batching)
and module 0.10.0 with the candidate driver and module 0.11.0. Use task-exclusive
EC2 hosts, Redis Software RAM, active verified 4× QPF, one primary/no replica,
matched pre-existing indexes, verified TLS and AOF `appendfsync-always`.

`run.py --root <private-fixture-root> --confirm-exclusive-fixture --role baseline`
runs the frozen current binary on the old-module host. `--role candidate` runs
both current and candidate binaries in shuffled order on the new-module host,
providing a control on the same machine with the legacy APIs. Never point this
controller at a shared database: every trial clears its owned database/indexes.
Provisioning follows the repository policy; credentials, tags and resource IDs
stay outside the checkout. The controller expects the private fixture receipt
from `benchmarks/copy-hset/prepare.sh`, `baseline-tests`, `candidate-tests` and
the normal Redis Software fixture installed with `make -C go redis-up`.

Identical public-API tests are compiled into both binaries:
`go/arrow_three_query_profile_test.go` and
`go/arrow_three_typed_profile_test.go`. Query timing includes ExecuteQuery through
final fetch/release and output materialization. Ingest timing includes
ExecuteUpdate, conversion, sending and acknowledgments. Both exclude setup,
input construction/binding and exact independent validation. Query trials run
a warm query before timing. Each cell has one discarded warmup plus seven
measured repetitions. Record command names and scan metrics as path evidence.

Synthetic workloads cover wide projections (3/13/32/64/105 of 105 stored columns),
filtered derived top-K (8,192/100,000 rows, LIMIT 100 OFFSET 7), and typed source
append (10,000 rows × 3/105 columns). These are fresh synthetic data loads;
no ClickBench dataset is used. Source values include integers above 2^53.
Validate every returned or inserted field against generated expected values.

Only benchmark-proven winners belong in `fastest`; `standard`, unsupported
schemas, old modules and unsafe routing cases retain their existing strategies.

The archived initial sweep used 13/32/105 projections. The final sweep repeats
all features and adds 3/64-column controls after narrowing wide-command routing
to dense projections. See [results](results/2026-12-14/README.md) for both complete
journals, exact frozen benchmark source, loaded-library hashes and cleanup.
