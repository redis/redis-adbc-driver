# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Ceiling.** In Flex mode a row-carrying Redis Function call may carry at
  most 24 MiB (25,165,824 bytes) of keys and arguments, counted as Redis
  counts them: the bytes of each key and argument, without RESP framing or
  the function name. Default mode keeps 64 MiB.
- **Margin.** The measured limit was about 57.5 MiB including the Lua heap
  already in use, and the heap can still hold the previous call's arguments.
  Two calls at 24 MiB plus the 1 MiB base heap come to 49 MiB, leaving about
  8.5 MiB. Multi-row batches already target 1 MiB, so only a single wide row
  reaches the ceiling.
- **Managed row batches** (`snapshotRowBatch`: SQL INSERT, UPDATE and DELETE,
  Arrow ingestion, rekeying and import output). Flex mode counts the call's
  keys and arguments after building it. Above the ceiling it returns
  InvalidArgument with
  `snapshot insert batch byte limit exceeded`, sends nothing and reads no
  outcome. The function's own 64 MiB check stays as it is.
- **Unmanaged and live source INSERT** (one function call per row). The
  existing per-row size check uses 24 MiB in Flex mode: InvalidArgument,
  `<mode> INSERT row exceeds 24 MiB`, with the acknowledged count unchanged.
- **Import journal pages.** The single-pair page limit is 24 MiB in Flex
  mode, with the existing `import journal page exceeds byte limit` refusal.
- **Unchanged.** Compaction copies carry rows already written within the
  ceiling. A refusal by Redis itself (for example, a heap other scripts
  filled) is still a direct error, resolved and never replayed as before.
