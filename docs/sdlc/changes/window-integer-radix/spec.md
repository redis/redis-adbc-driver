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

[Intent](intent.md) · [Verification plan](plan.md)
