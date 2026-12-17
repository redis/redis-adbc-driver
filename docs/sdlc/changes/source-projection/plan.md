# Implementation and validation

1. Discover the module command without shifting existing capability positions.
2. Add bounded tagged-key pages to live and unmanaged projection reads.
3. Check SQL parity with the full-HASH path for both modes with and without
   secondary indexes. Exercise all-NULL, exact integer, duplicate projections,
   wrong-type fallback, and mixed tags on a verified Redis Software fixture.
4. Compare 1,000 and 10,000 records on matched direct physical-shard EC2 paths.
