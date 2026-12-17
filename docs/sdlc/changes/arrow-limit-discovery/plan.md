# Implementation and validation plan

See [intent](intent.md) and [specification](spec.md). No merge approval is implied.

1. Add a failing JSON discovery regression and replace the four-element decoder.
2. Refresh budgets inside packed/typed source batch loops. Update independent
   capability probes without displacing unrelated reply positions.
3. Test dynamic row/byte/value budgets, wide exact-value writes, failures and
   acknowledged prefixes on a dedicated verified Software 4x QPF fixture.
4. Update active option/ACL documentation and add a focused module-backed CI job.
5. Run unit and focused race/integration checks, inspect ownership/no-replay
   behavior, record evidence, commit and open a draft PR linked to module #112.

Validation results will be recorded in [validation.md](validation.md).

Implementation and local validation are complete; see [validation](validation.md).
The focused CI job uses the existing private-module read credential and skips
fork PRs, which cannot receive it. Internal module sources/build layers stay out
of public caches and artifacts. Draft PR submission follows these local checks;
GitHub CI is recorded independently on the PR.
