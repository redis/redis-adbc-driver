# Specification

Read the fixed-size witness records in bounded chunks. Keep the existing
reply byte cap, partial record checks, signed order validation and
snapshot revalidation. For sorted replies, reuse an advancing cursor
in the requested key list before using binary search on the remaining
suffix. Reset the cursor per member.

Pack up to four narrowed commands within the existing one MiB pipeline
limit by counting their actual arguments and conservative RESP overhead.
Preserve command order and the legacy authorization path.

Each optimization has a separate opt-out through
`REDIS_ARROW_WITNESS_STREAM_REPLY`,
`REDIS_ARROW_WITNESS_ORDERED_VALIDATION`, or
`REDIS_ARROW_WITNESS_ADAPTIVE_PIPELINE`. Metrics count replies decoded
in chunks, direct cursor matches, and request waves.

[Intent](intent.md) · [Verification plan](plan.md)
