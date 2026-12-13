# Projected witness pruning verification

Run decoder and page selection tests for inclusive signed extrema, disjoint
and overlapping ranges, unknown secondary bounds, all-NULL primary bounds,
and a manifest row-count mismatch. Run the paired EXISTS and NOT EXISTS sparse
fixture on Redis Software with the Arrow module from the parent change. Its
pruning-on and pruning-off runs must agree on SQL results and reply bytes,
with fewer pages and fewer bytes of requested keys when pruning is on.

See [intent](intent.md) and [specification](spec.md).
