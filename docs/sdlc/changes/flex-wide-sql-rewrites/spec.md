# Managed SQL rewrite contract

- Let managed CREATE TABLE AS, ALTER TABLE and CREATE INDEX rewrites, and
  materialized-view creation and refresh use the existing Flex SQL staging
  path for oversized singleton row images up to the 64 MiB packet bound.
- Stage the complete image in an expiring HASH with HSET. Publish it with
  the existing writer fence and bounded Redis Function. The managed
  snapshot still publishes the relation and its index as one generation.
- A refresh that rejects a later row preserves the previously published
  materialized view and cleans up staged images. Keep the 24 MiB function
  budget for utility callers, including Arrow ingestion and import.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
