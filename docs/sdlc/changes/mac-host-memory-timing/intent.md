# Intent

Requested 2026-12-02 (UTC) by the user, who chose this PR ("Mac timing limits") when asked what a new PR should contain. Base: main `299be31f`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Background:
- **The slowdown.** On 2026-12-01, the local Redis Software Flex fixture on a Mac ran TPC-DS SF1 Q16 in 12.6–15.0 s in the early morning (UTC). By the afternoon it took 191–211 s, and Q78 went from 25–30 s to 72–104 s (160 s on a cold first run).
- **What did and didn't change.** The data, driver and server settings were unchanged. Neither the Redis nor the driver diagnostics showed a cause: the shard was idle, and its memory was unchanged.
- **The cause found.** macOS was compressing and swapping the Docker Desktop VM's memory. During a slow Q16, the host decompressed 383–1,437 MiB/s.
- **Remedies that didn't work.** Lowering the VM from 32,950 MiB to 24,576 MiB, rebooting the Mac and doing a fresh load each helped. None of them gave timings near the morning's: the load and the queries brought the compression back within minutes.
- **What the record lacked.** Nothing in the harness records or the repository's benchmark provenance mentioned host memory. The client route was not involved: the client shared the server's Linux network namespace, not the macOS published-port route of the [2026-11-14 transport controls](../../../../benchmarks/point-valid-isolation/README.md).

Outcome wanted:
- **A dated record** of the evidence: timings with host compression rates, idle and during each query, across every remedy tried.
- **A check in the harness README**, to run before trusting a local macOS Docker Desktop timing: sample `vm_stat` idle and during the query, and record the rates with the result.

Scope:
- Documentation only. There is no harness, driver or measurement change.
- Historical results keep their recorded environment. Earlier SF1 Flex timings from Docker Desktop on macOS carry no host-compression sample. This record does not relabel them; whether they were host-limited is unknown.
- Not established: why macOS keeps compressing a VM that fits in host RAM. One untested explanation is that the VM's disk reads also fill the host's file cache. And no valid run has a host sample yet, so the threshold below is a proposal.
