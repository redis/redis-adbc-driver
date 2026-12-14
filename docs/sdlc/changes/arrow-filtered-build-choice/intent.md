# Choose aggregate join builds after page pruning

Drafted 2026-12-12 for Albert Wong from driver main `3ee7a1eb`.

Ordinary two-table aggregate joins choose their build side from raw row counts.
A larger table can have fewer retained rows after its date/range predicates
exclude immutable projected pages. Building the unfiltered input costs more
memory and can exceed the module's duplicate-chain limit, causing fallback.
Grouped window joins already compare the page-pruned sizes.

Apply that comparison to eligible ordinary scalar and grouped INNER joins.
See [specification](spec.md) and [implementation and validation](plan.md).
