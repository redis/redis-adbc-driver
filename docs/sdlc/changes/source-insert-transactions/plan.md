# Plan and evidence

See [intent](intent.md) and [contract](spec.md).

1. Inspect native, packed and managed insertion boundaries and client retry behavior.
2. Add conservative shared-tag transaction selection to the native source writer.
3. Exercise routing, partial acknowledgments, collisions, cancellation and lost replies.
4. Run Software tests with verified active 4× QPF and benchmark frozen parent and
   candidate binaries on a task-exclusive EC2 host, with Linux loopback TLS.
5. Collect sanitized samples, review correctness/ownership/error boundaries,
   terminate the owned instance and verify root-volume deletion.

Private provisioning policy verified earlier in this session remains within its
24-hour validity gate; the controller revalidated it before creation. The new
instance, encrypted root and network interface received required creation-time
ownership tags. Existing shared networking/IAM resources are unchanged. Internal
policy references, owner values, credentials and resource identifiers stay private.

Local unit suites (`env -u REDIS_URI go test -count=1 -p 1 ./...`), focused
routing/direct transaction tests and `go vet ./...` passed. The targeted
Software source-write suite passed with zero selected-test skips, including real
queue-time EXEC abort, collision preservation, lost-reply lower bounds, cancellation,
NULL omission, binary values, unmanaged creation and singleton/mixed-tag routing.
A/B measurement and final cleanup are in progress. No release or human review
approval is claimed.

The initial 96-trial exploratory run demonstrated the durable gain and an
approximately 6–11% persistence-disabled overhead. Its complete data and source
were retained privately. Per the user's explicit performance policy, the final
implementation enables this automatically in the existing default `fastest`
profile; `standard` retains the previous pipeline strategy. No extra opt-in is
introduced. The final profile-wired build is being independently rebenchmarked
against its parent; preliminary results will not be relabeled as final results.

Final evidence: [A/B report](../../../../benchmarks/source-insert-transactions/results/2026-12-14/README.md).
The final frozen fastest-profile build completed all 96 trials (84 measured,
12 warmups), each with exact full-field validation. With AOF every write and
shared-tag keys, medians improved from 9.5797 to 4.3936 s for 105 fields and
0.9436 to 0.5157 s for three fields. Untagged controls changed by less than 1%.
Persistence-disabled controls measured 6.9–10.1% overhead; this remains documented
while the optimization is automatically part of fastest per user policy.

Final local unit suites and go vet passed. The final Software suite passed all
11 selected top-level tests and 11 subtests with no selected-test skips, including
explicit proof of default/fastest enablement and standard's prior pipeline path.
The matrix/source audit passed and rejected missing, duplicate, unvalidated and
wrong-profile evidence. Formatting, documentation links and privacy checks passed.
The one owned EC2 instance was terminated, and its root volume and primary network
interface were verified deleted. Existing shared infrastructure was unchanged.

Review: inspected correctness/lifecycle, source ownership/ACLs, bounded work,
profile propagation, non-replay and partial counts, and source/timing provenance.
No actionable change-specific finding remains. Software validation used one
primary behind the database proxy; Cluster API behavior has routing-unit coverage,
not a new live Cluster API run. New module proposals are documented separately
and carry no measured speedup claim. No human approval, merge or release is claimed.
