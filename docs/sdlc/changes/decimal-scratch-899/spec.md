# Spec for exact decimal scratch (#899)

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Baseline: `88e23655`. Status: implementation and local/EC2 validation complete; human review pending.

Only existing exact deterministic aggregate input DAG arithmetic (+, -, *) may reuse per-node destinations. No mutation of input/cached sibling/shared literals/group representatives/retained Arrow results. Preserve result type, precision/scale, SQL errors, NULL and left-to-right evaluation. Division, casts, unknown literals and unsupported shapes retain the existing evaluator. Bound scratch retention and release on completion/cancellation. No new public options or stored format. Differential randomized/boundary/alias/concurrency/spill checks precede Software RAM active 4x QPF tests and complete four-product SF 0.1 validation.

See [intent](intent.md), [plan](plan.md).

See [validation](validation.md) for actual evidence.
