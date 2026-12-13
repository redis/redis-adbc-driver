# Prove an oversized prepared dimension before scanning

The Arrow preparation limit counts incoming dimension rows before key retention and residual reduction. An unfiltered direct dimension whose pinned single non-overlay generation proves a visible count above the limit cannot finish preparation. The optimizer skips only the optional prepared attempt and uses the established streamed join. Filtered leaves, branch joins, overlays, and leaves that can be narrowed through cross-dimension predicates retain their existing admission path.

Set `REDIS_ARROW_PREPARED_SNOWFLAKE_CAP_PROOF=0` for the control. `prepared_snowflake_cap_skips` counts metadata-proven refusals. `prepared_snowflake_cap_hits` counts prepared attempts that reach their dimension limit at runtime.

[Intent](intent.md) · [Verification](plan.md)
