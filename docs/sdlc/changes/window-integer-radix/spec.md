# Specification

Try the existing order proof first. An unsorted partition can use the
stable radix path when it has one integer or DATE order key and 1,024 to
262,144 input rows. All non-NULL keys must belong to one compatible
domain. Encode the signed value into unsigned order and invert the code
for descending order. Place NULLs according to the SQL order and retain
input order for equal keys.

Comparison sorting remains available for other partitions. Check for
cancellation during validation and each radix pass. Worst-case per-partition
scratch is 8 MiB. `REDIS_WINDOW_RADIX_SORT=0` enables comparison with the
previous path. `window_radix_sort_partitions` counts completed partitions.

A window group with one integer partition key and at least 1,024 input
rows uses a native integer map after validating its key domain. Groups
retain their first occurrence order, with all NULLs forming one group.
Set `REDIS_WINDOW_INTEGER_PARTITIONS=0` to use the original key encoding.
`window_integer_partition_rows` records rows assigned by the integer map.

Running MIN and MAX may skip materializing frame bounds and a deque for
an explicit prefix ROWS frame with no exclusions and an exact integer,
DATE, or decimal argument. Preserve the latest tie and NULL behavior.
Set `REDIS_WINDOW_RUNNING_EXTREMA=0` for the frame evaluator.
`window_running_extrema_rows` counts result rows computed for eligible calls.

[Intent](intent.md) · [Verification plan](plan.md)
