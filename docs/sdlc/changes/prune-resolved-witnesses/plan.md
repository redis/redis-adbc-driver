# Validation

1. Check compact and legacy receipt validation, overlapping page ranges and signed endpoints.
2. Run the grouped projected EXISTS fixture with both toggle values and confirm unchanged results.
3. Benchmark native TPC-H Q4 on one loaded dedicated EC2 instance. Keep the canonical projection and engine setup fixed and compare exact result hashes, request bytes, pages and elapsed time.
