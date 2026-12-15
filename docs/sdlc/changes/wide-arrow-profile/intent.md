# Remaining wide-export overhead

Requested December 14, 2026. Status: implemented, measured and audited.
Starting driver revision: `3538ccb4a54e6349f726308f52379b886e68ebe8`, with the prior one-pass module patch from the [matched benchmark](../../../../benchmarks/wide-transfer/arrow-postgresql/README.md).

Profile the remaining Redis wide-export cost, improve the driver/module where justified, and repeat the identical 100,000 × 105-column matched ADBC export benchmark on two dedicated EC2 hosts. Preserve earlier measurements and full typed-value equality. Keep operational artifacts private and clean up temporary instances/storage.

See [specification](spec.md) and [plan](plan.md).
