# Validation and review

Date: 2026-12-15. Automated agent review; no human approval inferred.
See [contract](spec.md), [plan](plan.md), and
[complete results](../../../../benchmarks/insert-batches/results/2026-12-15/README.md).

- Local driver unit suite (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test
  -count=1 -p 1 ./...`) and vet passed on the final production implementation.
  Added protocol-boundary test code is compiled and exercised on both final hosts.
- Both native ARM64 module builds passed locked unit tests (142 passed, 8 ignored),
  release builds and package inventory/version/key-routing checks. Ignored tests
  are not counted as passes. Source manifests and package/loaded DSO hashes agree.
- Both final Software fixtures pass 24 targeted groups/subtests with active verified
  4× QPF. Tests cover driver option/discovery/negotiation, large packed/typed
  values above 2^53, 8192 success/8193 rejection, configured ceilings, malformed/
  byte-heavy requests, collisions, stale guards, native ACLs, optional refusal,
  cancellation, lost replies, exact primitive buffers and acknowledged-prefix
  handling after a mid-stream administrative reduction. No uncertain write replay.
  This does not claim a run of the entire Software integration suite.
- The complete two-host sweep has 224 trials, followed by 64 final automatic-
  default confirmation trials. Total: 252 measured and 36 discarded warmups;
  eight extra smoke trials are separate. All requested stored fields validate.
  The reporter verifies complete matrices, unique repeats, module/binary/source
  identity, active QPF, native/API AOF always, resource/OOM evidence, actual
  command counts, canary samples and the recorded latency admission policy.
- Fastest/module defaults select 4096; standard and old/ACL-hidden optional
  capability paths retain 128. Fixed 1-MiB, 128-field and 65536-cell limits remain.
  The live 4096-row validation window is preserved; 8192 is an equivalent live
  control. Selected canary p99/max remain within 100/250 ms on both final hosts.
  Throughput gains and higher neighbor latency are both reported; no universal
  latency or saturated-capacity guarantee is inferred from these two fixtures.
- Initial Software setup allowlist was extended for native 12/semantic 0.12.0.
  Final fixtures were recreated to load the rebuilt same-version package after
  the module deletion API returned HTTP 405; all final native hashes/settings
  and correctness checks were verified before timing.
- Historical COPY tables retain their actual old sources, inputs and clocks;
  no new PostgreSQL, Python/C-API, ClickBench, Flex or replicated result is claimed.
- Both instances, both root volumes and both primary interfaces were verified
  deleted. Aggregate compute estimate is recorded separately from storage/network.
  Internal source overlays, policy/owner values, credentials, licenses, operational
  logs and infrastructure identifiers remain private.

Final checks also passed: audit rejection of unvalidated samples and incorrect
automatic-path command counts, artifact JSON/Python/Markdown/privacy checks,
final module source-manifest equality, gofmt, and both repositories’ diff checks.

Review passes: correctness/lifecycle (bounds before writes, partial/uncertain
outcomes, default propagation and cleanup); security/ownership (native ACLs,
strict TLS, exclusive fixtures and private artifacts); intent/evidence (automatic
fastest defaults, admitted/excluded results and complete provenance). No actionable
findings remain from this review. Seven samples per cell and a single outstanding
canary GET limit statistical/tail generalization.

## Post-pull integration checks

Rebased the driver onto main `1b71d26e` and the companion module onto main
`e7fcf9d`. Preserved the upstream full-width segment capability at optional reply
46 and appended insert-limit discovery at reply 47 (zero based). The expanded
independence test checks all 32 presence combinations and truncated replies.
Local unit-only Go tests (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1
-p 1 ./...`), focused capability tests and `go vet ./...` passed. Redis integration
coverage is the earlier verified Software campaign, not a post-rebase rerun.
The rebased module's local `cargo test --locked` passed 143 tests, with eight
ignored. The offline benchmark audit passed unchanged. Benchmark results remain
pinned to the archived measured sources; these integration checks do not relabel
the EC2 timings as measurements of the rebased sources.
