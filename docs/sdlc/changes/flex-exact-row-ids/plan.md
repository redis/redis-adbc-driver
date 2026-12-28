# Implementation and verification

1. Reproduce the managed INSERT refusal when the hidden row ID crosses 2^53.
2. Share exact managed allocation across RAM and Flex. Keep the Search window
   heuristic within its precision and planning bounds.
3. Test inserts, comparisons, aggregates, updates, deletes, parallel append,
   pinned counters and overflow on verified Redis Software RAM and Flex.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
