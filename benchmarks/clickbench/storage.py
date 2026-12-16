"""Explicit ClickBench storage intent; this does not certify server support."""

FULL_ROWS = 99_997_497


def storage_mode(rows, requested=None):
    mode = requested or ("flex" if rows == FULL_ROWS else "ram")
    if mode not in ("ram", "flex"):
        raise ValueError("Storage must be ram or flex")
    return mode


def driver_options(mode):
    if mode not in ("ram", "flex"):
        raise ValueError("Storage must be ram or flex")
    return {"adbc.redis.flex": "true" if mode == "flex" else "false",
            "adbc.redis.schema_ownership": "managed",
            "adbc.redis.live_tables": "false",
            "adbc.redis.default_schema": "public"}
