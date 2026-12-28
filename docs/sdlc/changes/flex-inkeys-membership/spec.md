# Membership contract

Flex keeps positive singleton INKEYS results. After a miss, a native TYPE
check excludes missing keys and non-HASH keys. For remaining misses, two
reads of the same application index, both without INKEYS, supply a match-all
count and a complete list of fewer than 4,096 document keys. The counts and
list length must agree and the replies must be warning-free. Duplicate
document keys represent one SQL member. An unverifiable miss fails the batch
before any of its rows escape. The proof is local to the batch and does not
provide snapshot isolation for the live source.

Unmanaged SQL reads and writes, retained partitions, and retained capture for
managed foreign imports use the same Flex membership path. Live registrations
use their prefix and recheck SQL predicates on the fetched HASHes. RAM keeps
its singleton checks. The existing unmanaged write-side size guards stay in
effect.

See the [intent](intent.md) and [plan](plan.md).
