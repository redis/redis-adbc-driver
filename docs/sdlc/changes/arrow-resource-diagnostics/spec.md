# Contract

See [intent](intent.md), [plan](plan.md), and [validation](validation.md).

- On successful existing source-insert ARROW.LIMITS discovery, capture
  `segment-postings-max-memory` (0..25165824 bytes) and `worker-queue-limit`
  (1..1024 waiting jobs), plus the client's UTC `observed_at`.
- Add an optional `arrow_module_limits` object to version-1 execution JSON. Publish
  an immutable observation atomically; concurrent sampling must not mix replies.
- Keep only the last valid observation per execution, with bounded memory. Do not
  infer cluster-wide settings or expose routing keys, endpoints or raw replies.
- Omit the object before discovery and for executions without source-insert
  discovery. Invalid/missing diagnostic fields or failed admission discovery
  preserve the previous valid observation without changing execution outcomes.
- No additional Redis requests, CONFIG grants, defaults, public options, retries,
  storage changes or diagnostic recording in metrics-only mode.
- Tests must cover final JSON, changed/zero/boundary values, malformed and failed
  discoveries, concurrent snapshots, privacy and unchanged admission/request count.
