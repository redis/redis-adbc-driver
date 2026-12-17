# Native HASH creation experiment

Test whether creating an eligible wide Redis HASH in one listpack append
shortens typed Arrow ingestion while keeping the ordinary Redis HASH contract
shared by native Redis clients and ADBC SQL. Measure complete load time,
per-HASH memory and neighboring GET latency at 10,000 rows.

[Specification](spec.md) · [Verification](plan.md)
