# Plan and validation

1. Extend only the shared fastest/all-features projection declarations.
2. Run existing EC2 runner tests and syntax checks.
3. On dedicated Software fixtures, compare original/corrected TPCDS profiles
   with the same baseline, then run candidate regression checks.
4. Pin corrected TPCH projection for both execution revisions.

Existing EC2 runner tests pass (eight cases). The completed [EC2 report](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/7c8dd71c2d760d924d6f71ca17b99ae929dacec2/docs/performance/results/conditional-parallel-ec2-2026-12-12/REPORT.md) compares identical baseline binaries/source data on original and corrected
item profiles: Q3 67.078→13.065 ms and Q55 12.806→7.756 ms, with Q7/Q19
controls nearly unchanged. Loading and projection publication are untimed;
these fresh-fixture comparisons remain descriptive. Later binary phases hold
the corrected profile constant. See [intent](intent.md) and [spec](spec.md).
