# Implementation and verification

- Compare Unicode, legacy malformed UTF-8, empty strings, NULLs, and decimal
  predicates against the unchanged SQL evaluator.
- Check rejection of unsupported types, coercions, and substring arguments.
- Run a scalar AVG and complete Q22-shaped grouped anti-join on Redis Software
  with verified 4× QPF, with the feature on and off.
- Compare dedicated EC2 timings, query validation, and the execution receipt.

See [intent](intent.md) and [specification](spec.md).
