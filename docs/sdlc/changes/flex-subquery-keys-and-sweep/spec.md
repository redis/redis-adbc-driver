# Sweep and explicit key lookup contracts

- Run identical SQL on verified RAM and Flex fixtures. The broad sweep reuses
  pgdiff SQL, setup and connection labels. The report separates fixture
  failures from comparable outcomes and flags changes on baseline RAM.
- Build a local Git reference or accept an existing driver file for the
  baseline. Run the baseline and candidate over the same case definitions
  with independent fixture lifetimes.
- Expand named query templates and predicate variants into stable case IDs.
- Reuse cached scalar result rows from positive, uncorrelated key membership
  subqueries. Apply the existing bounds and preserve prefix scope, application
  index FILTER, and the residual SQL predicate. The key planner does not run
  a previously unevaluated subquery.
- Accept explicit concatenation of key constants within the same bounds.
  Keep the 16,383-document explicit membership proof and the 4,095-document
  scan proof.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
