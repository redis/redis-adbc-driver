# Verification

- Compare row order and peer boundaries against the full sort for fully
  ordered input, descending leading-key runs with NULL peers, an unordered
  leading key, and incompatible key domains.
- Run SQL with the optimization on and off, validate the full result against
  a generated checksum, and assert the execution receipt.
- Measure ordered-prefix and unordered controls on the same candidate binary
  on dedicated EC2 with verified Redis Software 4× QPF. Include TPC-DS Q51
  among the selected queries and use query receipts to identify path use.

See [intent](intent.md) and [specification](spec.md).
