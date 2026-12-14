# Table-join probe pipelines

The Arrow driver sends up to two non-final probe commands per exchange using
the existing binary Arrow stream. Each command retains its four-page cap.
The driver merges replies in probe order. The final command consumes the
prepared handle, so it runs in a separate exchange after prior replies have
arrived. Each reply retains its own socket read timeout, capped by the
statement deadline.

On a complete Redis error, the driver retains the first failure and drains
subsequent replies without decoding their Arrow payloads. If framing fails
during the drain, it discards the connection. The existing partial-state and
snapshot checks apply to all successful replies.

Set `REDIS_ARROW_SEGMENT_TABLE_JOIN_PIPELINE=0` to send every probe
separately. The statement metric `managed_table_join_pipelines` counts
successful two-command exchanges. The OLAP evidence collector records it
when the driver provides it.

See the [intent](intent.md) and [verification plan](plan.md).
