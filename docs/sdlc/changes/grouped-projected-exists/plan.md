# Implementation and verification

- Validate a TPC-H Q4-shaped query with the grouped path disabled and enabled on Redis Software with verified active 4× QPF.
- Check exact group counts for duplicate outer and inner keys, NULL keys and group names, absent matches, NULL dates, equal dates and the exclusive date boundary.
- Require witness command usage and fewer decoded HASH rows. The local fixture passed with 3,682 baseline rows, 1,785 candidate rows, and one projected witness page.
- Measure the original and changed full-fetch path on the dedicated Arm64 EC2 fixture.

[Intent](intent.md) · [Specification](spec.md)
