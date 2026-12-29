# Wide live SQL write contract

- A Flex live SQL INSERT or set-only UPDATE exceeding the 24 MiB function
  budget may use one native HSET within a conservative 64 MiB row packet
  budget. The INSERT preflights all row sizes before sending any mutations.
- WATCH protects the source key's existence check through EXEC. INSERT
  preserves duplicate-key checks. UPDATE requires an existing key and
  preserves its key TTL and any fields outside the update. A WATCH conflict
  returns SQLSTATE 40001. The driver validates registration identity and
  stops on an uncertain EXEC outcome without replaying the row.
- The large-row path requires WATCH and MULTI/EXEC permissions in addition
  to the normal key permissions. Changes with both HSET and HDEL and live
  Arrow input retain their existing paths.

See the [intent](intent.md) and [plan](plan.md).
