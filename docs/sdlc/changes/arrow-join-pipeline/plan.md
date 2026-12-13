# Implementation and verification

- Reuse the direct Arrow pipeline in the table-join probe loop. Check that the
  final request drains the prepared handle after the earlier exchanges.
- Test that a complete native error preserves first-error precedence, drains
  the later payload, and leaves the socket aligned for the next request.
- Run the nine-page SQL regression on Redis Software with verified 4× QPF.
  Compare the full ordered result and the pipeline receipt with the gate on
  and off.
- Run paired suite benchmarks on dedicated EC2 hosts. Record query parity,
  full-fetch latency, and the pipeline receipt alongside the existing module
  metrics. Use one-batch queries to check the short path.

The focused tests passed on Redis Software 8.8 with verified 4× QPF and
TLS. The nine-page LEFT join returned identical rows with the gate on and
off. Its probe exchanges fell from three to two, and the enabled path
reported one two-command pipeline. The socket test also verified reuse
after the first error was returned and the later payload drained. It also
verified that the second reply gets a fresh socket timeout when the socket
limit is earlier, and that the driver retains an earlier statement deadline
without setting another socket deadline.

The [dedicated EC2 results](../../../../benchmarks/olap-release/results/postgresql-inspired-pipeline-sf01-ec2-2026-12-12/README.md)
record all 134 validated Redis query pairs, the same-binary SSB pipeline
control, and the direct module reduction measurements.

See the [intent](intent.md) and [specification](spec.md).
