# Flex v2 Arrow capabilities

On Redis Software Flex v2 with Search on disk, the matching module can
advertise HASH writes, compute, segments, and the Arrow Search bridge in
`ARROW.INFO`. The driver verifies the endpoint's storage and Search
capabilities and checks each command it uses. The existing read-only Flex
package continues to serve Arrow HASH reads. Endpoints without a matching
module use go-redis in automatic mode.

Flex retains its Search and row-size limits. HASH writes check those limits
before enabling a packed or typed command. Arrow Search uses the existing
bounded local ordering path where the Flex index cannot use SORTABLE.
Segment encodings and snapshot visibility rules apply on both storage tiers.

[Intent](intent.md) · [Plan and verification](plan.md)
