# Staged managed SQL row contract

- Keep ordinary row batches and the existing 24 MiB Redis Function ceiling.
  Allow a larger bounded singleton image for SQL INSERT, UPDATE and MERGE up
  to the existing 64 MiB packet ceiling.
- Put the image in an expiring, off-index scratch HASH using native HSET.
  Publish it in the existing row-batch function after checking the writer
  lease, generation ownership, target identity and directory state.
- Keep the same durable batch acknowledgment, and never replay a write after
  an uncertain reply. Unacknowledged or rejected staging cannot publish a row.
- Keep separate limits for Arrow, foreign import, and other utility paths.
  The SQL path needs temporary space for a scratch HASH and the commands
  RENAME and PERSIST in addition to the usual writer grants.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
