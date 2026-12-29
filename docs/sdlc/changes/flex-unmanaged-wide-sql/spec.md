# Unmanaged SQL fallback contracts

- After the atomic UPDATE check exhausts its work budget, measure a wide
  HASH using read-only pages on one watched connection. The conservative
  byte bound excludes fields being replaced or deleted and includes their
  final sizes. At most 8,192 HSCAN pages are requested per check. Keep the
  8 MiB growth limit and the preflight before any statement row changes.
- Accept the measurement only after EXEC confirms the watched image is
  unchanged. Check again under WATCH at write time, use the existing
  row mutation and catalog pin checks, and never replay an uncertain EXEC.
  A watch conflict returns SQLSTATE 40001. The fallback requires native
  WATCH and transaction permissions on the source.
- A single explicit source key lookup may verify up to 16,383 documents
  in one warning-free, complete FT.SEARCH reply after an INKEYS miss.
  Foreign-index key equality uses this path inside any registered source
  prefix, including nested keys.
  Scan and retained capture budgets remain at 4,095. Match exact document
  keys returned by the application index and preserve its filter semantics.

See the [intent](intent.md) and [plan](plan.md).
