# Published index requirements

The experimental path is enabled by setting `REDIS_ARROW_SEARCH_DATE_WITNESS=1`. It applies to a pure grouped EXISTS with a two-column DATE comparison over one pinned managed generation. It uses the existing index completeness and row-directory checks. Both dates must be present as exact sortable day values. Requested order keys must have up to twelve decimal digits, fit the inner key type, and use the existing exact integer key unions.

Each bounded aggregation returns one row per matching key. Every returned key must be a unique member of its request. An unavailable index, invalid receipt, or exceeded limit falls back to the current projected witness. The selected outer rows and their aggregate counts follow the existing path.
