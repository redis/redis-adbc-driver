# Fact reduction protocol

The Arrow driver uses the optional `ARROW.SEGMENT.FACTREDUCE` command for an
eligible fact-only fixed-point aggregate over one to four selected pages when
the JSON plan is at most 8 KiB. The module validates the same plan and pages
that the existing reducer would use and returns one Arrow IPC partial. The
driver validates the same snapshot pin and merges the same partial result.

The Redis Software manifest declares all segment arguments as read keys.
The module requires distinct keys from one managed projection. It uses the
existing bounded worker queue and does not register a plan handle. A complete
unknown-command or ACL error from this optional command lets the driver use
the registered-plan path. The driver also uses that path for larger requests,
modules without the capability, and when
`REDIS_ARROW_SEGMENT_FACTREDUCE=0`.

See [intent](intent.md) and [verification](plan.md).
