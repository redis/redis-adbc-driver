# Plan and validation

1. Extend only the shared fastest/all-features projection declarations.
2. Run existing EC2 runner tests and syntax checks.
3. On dedicated Software fixtures, compare original/corrected TPCDS profiles
   with the same baseline, then run candidate regression checks.
4. Pin corrected TPCH projection for both execution revisions.

Live EC2 evidence is pending. See [intent](intent.md) and [spec](spec.md).
