# Implementation and verification

- Compare the existing path and streamed path on verified Redis Software 8.8 with the Arrow module and active 4× QPF.
- Exercise duplicate joins and duplicate exclusions, NULL outer keys, an empty exclusion result, and a NULL exclusion value.
- Decode and compare all 2,762 complete, ordered TPC-H Q16 rows with DuckDB in the local scale factor 0.1 fixture. Alternating controls with the same expanded projection measured 871.02 and 886.22 ms with the path disabled, and 275.38 and 270.09 ms with it enabled. Each batch had four timed fetches after a warm-up. The adapter received 11,644 Arrow-filtered rows in both modes and reported 11,632 distinct group/key pairs for the streamed path.
- Run the original and candidate queries on dedicated Arm64 EC2 under the same full profile.

[Intent](intent.md) · [Specification](spec.md)
