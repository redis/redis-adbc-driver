"""Explicit managed mode for analytical and snapshot integration scenarios."""

MANAGED_DB_OPTIONS = {
    "adbc.redis.schema_ownership": "managed",
    "adbc.redis.default_schema": "public",
    "adbc.redis.live_tables": "false",
}
