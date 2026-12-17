# Immutable segment benchmark specification

Use the existing 105-column fixture and profile timing boundaries at 1,000 and
10,000 records. Write immutable pages with `ARROW.SEGMENT.SET.V3`, read their
entire width with bounded `ARROW.SEGMENT.PROJECT` slices and normalize values for
the shared digest. Discover effective limits from the routed shard. Verify
every acknowledgment, logical type mapping, row order and field value.

Run on a disposable Redis Software fixture with active 4× QPF. Measured EC2
runs share the native shard listener and durable settings of the HASH controls.
Keep index work and ADBC publication out of the segment control. Capture
message sizes and page memory outside validation comparisons as described in
the [benchmark runner](../../../../benchmarks/direct-copy-arrow/README.md).

[Intent](intent.md) · [Validation plan](plan.md)
