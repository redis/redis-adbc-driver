# Specification

Retain every optional COMMAND INFO probe from both branches. Keep main's positive-plan and positive-execution commands at zero-based reply positions 22 and 23; keep integer ranges at position 24 and join-plan DROP at position 25, and append V10 DATE at position 26. Positive joins require both replies; DATE joins require their own reply and projection prerequisites. Missing commands and truncated replies must disable only the affected capability. V9 remains at position 21.

The name-based regression covers all 32 combinations of the two positive commands, integer ranges, DROP command and DATE command, with reply lengths 21 through 27. Existing capability and DATE binding tests remain applicable. See [intent](intent.md) and [plan](plan.md).

DATE and integer-range binder entry points retain their separate protocol capabilities. Plans requiring both native formats fall back until combined protocol support is verified.
