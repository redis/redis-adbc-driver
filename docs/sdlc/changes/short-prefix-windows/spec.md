# Short partition comparison and peer elision

For eligible single-key partitions of 8 to 1,023 rows, prove the comparison
domain and compare signed integers or dates directly. Retain direction, NULL
placement, input row order for ties and the cancellable sort. Larger and
unsupported partitions use the existing dispatch.

For groups containing only explicitly unbounded-preceding through current-row
ROWS windows with no exclusions, omit peer storage when every function is
SUM, AVG, COUNT, MIN or MAX. These paths and their generic fallbacks use
partition positions. A group with any other frame or function keeps peer
layout. Each optimization has an independent gate and execution counter.

[Intent](intent.md) · [Verification plan](plan.md)
