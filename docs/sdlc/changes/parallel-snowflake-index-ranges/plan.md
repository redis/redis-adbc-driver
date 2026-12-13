# Verify bounded candidate reads

- Run the Snowflake SQL control against Redis Software with verified active 4× QPF. Require equal independent count and sum checks with both gate settings, positive indexed chunk counts and fewer decoded rows when enabled.
- Compare the canonical TPC-DS query and an isolated quarter-density join on dedicated Arm64 EC2. Record wall time, decoded rows, IPC bytes and candidate chunks with identical fully fetched results.
- Run the Go suite with the Redis integration environment removed.

[Intent](intent.md) · [Specification](spec.md)
