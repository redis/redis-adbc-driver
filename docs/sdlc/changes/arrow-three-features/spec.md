# Contract

See [intent](intent.md) and [plan](plan.md).

- A separate wide-read capability retains the original HMGET ACL check, managed
  prefix/witness requirements, field order/duplicates, NULLs, missing/WRONGTYPE
  behavior and read budgets. Scan dense managed HASHes once; keep the original
  native path for sparse/large objects or missing APIs.
- A versioned typed columnar source transport keeps primitive Arrow buffers
  typed through the driver, preserving native integers, dates/times/timestamps,
  strings/binary, booleans and NULL omission. Eligible inputs have exact types,
  explicit keys, complete schemas, native encodings and no row CHECK work.
  Validate the full conversion slice before mutation. Preserve source guards,
  collision policies, all positive acknowledgments, ACL/OOM checks, native AOF/
  replication/Search notifications, bounded work, and non-replayed unknown
  outcomes. Unsupported inputs use the prior path before submission; a confirmed
  refusal after an acknowledged prefix may only fall back on the remaining slice.
- Filtered top-K operates on complete immutable published managed projections.
  Initial eligibility excludes overlays/tombstones, private/retained/partition
  sources and unsupported SQL types/expressions. Such queries keep their existing
  visibility merge. Evaluate exact int64 arithmetic and three-valued predicates
  before bounded heap selection; check overflow on every matching row. Merge
  page-local candidates globally before OFFSET/LIMIT. Preserve observable ties
  through a PK ordering proof or equality of projected values for equal sort keys.
  Never prune partial aggregate groups. Validate leases, manifests, row counts
  and replies, and retain the module worker/memory budgets through completion.

Discover capabilities independently; older modules and standard retain prior
strategies. Compare actual ExecuteUpdate or ExecuteQuery-through-final-fetch
with identical inputs, indexes, durability, CPU/memory and verified TLS transport.
Retain exact source and all samples. Adopt measured winners into fastest; report
negative cases without claiming universal improvement.
