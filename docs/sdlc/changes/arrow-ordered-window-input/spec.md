# Window partition order reuse

For eligible partitions of at least 64 rows and up to eight sort keys, check
the evaluated keys with the window comparator. A fully sorted partition
records its peer boundaries during the check. If only the leading key is
ordered, sort the remaining keys within each leading-key run. Preserve the
input row-number tie-breaker, NULL ordering, and every existing window frame.

The proof accepts homogeneous comparable integer, Boolean, date and plain
text domains. Other inputs and unordered prefixes take the existing full
sort. The optimization uses the checked rows from this execution, regardless
of the scan source or whether a projection is present.

Set `REDIS_WINDOW_ORDER_REUSE=0` to use the full sort. The statement receipt
`window_order_reuse_partitions` counts partitions with a verified order or
ordered leading key.

See [intent](intent.md) and [verification](plan.md).
