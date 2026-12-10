# SQL reads through ARROW.SEARCH

Use `adbc.redis.arrow_search_table` on a statement when its source is an
application-owned Query Engine index over hashes or JSON documents. Install
[Apache Arrow for Redis](https://github.com/Redislabs-Solution-Architects/apachearrow-module/releases/tag/v0.0.1)
on the Redis Software database. That GitHub release registers module version
0.3.0. Give the statement's Redis user permission
to run `ARROW.SEARCH` and `FT.SEARCH` and read the index's prefixes.

The statement resolves its SQL table and columns from the binding and sends
`ARROW.SEARCH` over a direct RESP3 connection using the driver URI and
credentials. Each ADBC connection lazily pools up to eight sockets and leases
one exclusively for all pages of a SELECT. Failed or canceled reads discard
the socket. The pool uses the Redis Software database endpoint, including a
sharded database accessed through the proxy. Redis returns the Arrow IPC
stream as a binary RESP3 reply on the same connection. The driver still uses
its normal connection setup and clients for catalog operations and writes. This
mode reads application-owned, live indexes. Managed or shared snapshots,
SQL RBAC sessions, Flex, CUDA, and stream-required execution are outside
this mode.

## Example

Create an index on an existing JSON key prefix. For hashes, use `ON HASH`
and replace JSONPaths with the underlying hash field names.

```text
FT.CREATE idx:customers ON JSON PREFIX 1 customer: SCHEMA $.customer_id AS customer_id NUMERIC SORTABLE
```

```python
import json

with conn.cursor() as cursor:
    cursor.adbc_statement.set_options(**{
        "adbc.redis.arrow_search_table": json.dumps({
            "table": "customers",
            "index": "idx:customers",
            "storage": "JSON",
            "unique_sort": "customer_id",
            "columns": [
                {"name": "customer_id", "field": "$.customer_id", "type": "BIGINT",
                 "numeric_attribute": "customer_id"},
                {"name": "name", "field": "$.name", "type": "TEXT"},
            ],
        }),
    })
    cursor.execute("""
        SELECT customer_id, name
        FROM customers
        WHERE customer_id >= 100
        ORDER BY customer_id
        LIMIT 5000
    """)
    reader = cursor.fetch_record_batch()
    for batch in reader:
        print(batch.num_rows)
```

`schema` defaults to `public`. Column `field` is a hash field or a JSONPath
beginning with `$`. Types are `BIGINT`, `DOUBLE PRECISION`, `BOOLEAN`,
`TEXT` or unbounded character varying, and `BYTEA`. JSON `BYTEA` reads a
base64 string as bytes. Missing fields and JSON null yield Arrow null.
`numeric_attribute` declares the index's NUMERIC attribute for a BIGINT
column and must describe the same stored value as its projection.

## Query behavior

The binding applies to a single read-only SELECT over the named table. It
supports column projections, aliases, scalar comparisons and null tests
combined with Boolean operators, column ordering, LIMIT and OFFSET, and
one row of SQL parameters. Joins, aggregates, set operations, computed
projections, updates, and ADBC partitioned reads are outside this mode.
Set the option to the empty string to use the ordinary SQL planner again.

The driver pushes exact numeric predicates and ordering by the declared
`unique_sort` column to Query Engine. It uses the SQL evaluator for remaining
filters and ordering, including text equality and integers outside the
index's exact range. In that case, LIMIT and OFFSET apply after local SQL
evaluation.

For multiple pages, `unique_sort` must name a non-null, unique BIGINT column
with a sortable `numeric_attribute` and values strictly between −2⁵³ and 2⁵³.
Without it, use a LIMIT of at most 1,024 for results that fill a page.
The driver reads up to 1,024 rows per request, buffers up to 64 MiB of
IPC per SELECT, and caps local evaluation at 1,048,576 projected cells.
Pages are independent Query Engine reads. Use the application's ordinary
consistency rules if documents can change during a query.
