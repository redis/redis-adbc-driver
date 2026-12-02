# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md). This is proposed reporting guidance, not an enforced check.

**Applies to** timings measured on a macOS host whose Redis server or client runs in the Docker Desktop VM, whatever the client route.

**Check, before and during timing:**
- **Before:** sample the host's `vm_stat` `Decompressions` and `Compressions` counters 20 s apart with the fixture idle. Use the page size from `vm_stat`'s header: 16 KiB on Apple silicon. Record both rates in MiB/s, with `sysctl vm.swapusage`.
- **During:** take the same counters immediately before and after each timed query, or each pass, and record the rates over that span.
- **Report rule (proposed):** while the query's sustained host decompression exceeds 100 MiB/s, the timing is host-limited. Report it with the sampled rates, never as driver or server performance evidence, and don't compare it with unaffected runs.
  - Every sampled slow run on 2026-12-01 decompressed at least 383 MiB/s during the query.
  - No valid run has been sampled yet, so revise the threshold once one has.
- **Remedy:** free host memory and re-sample. Lowering the VM's memory, rebooting the host or a fresh load did not stop the compression on a 36 GiB host with this fixture (see [validation](validation.md)). For SF1 Flex timings that need to be valid, use a Linux host.

**Unchanged:**
- The harness's own provenance fields and the client-route rules.
- The earlier macOS published-port findings.
- The rule that historical results keep their recorded environment.
