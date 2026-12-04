# Plan

2026-12-03 (base main `681dcd68`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Build the Linux ARM64 library from main `681dcd68` with `go/build-linux.sh` and record its SHA-256.
2. Launch three EC2 hosts with the required naming and ownership tags in the creation request. Use Graviton `m7gd.4xlarge` hosts with a local NVMe instance store and a 10-hour shutdown guard. Their security group admits SSH only, from the developer's address and from inside the group; no Redis port is reachable from outside the host.
3. On each host, put Docker's data-root, its containerd image store and the Flex flash path on the NVMe instance store. Build the pinned client image and copy the driver library, the harness and that suite's private sources; check the source SHA-256s.
4. Per host, provision the Flex fixture with `go/flex-setup.sh`, using the same image digest as the local records and a 20 GiB container limit. Through the management API, set the Search disk settings to 8% / 2% / 3 MiB and AOF every second, then verify active 4x QPF (6 Search workers, `mnp`, 32 connections).
5. SF 0.1, all three hosts in parallel:
   - Load with `run.py <suite> --scale-factor 0.1 --load-only`.
   - Record each index's `FT.CREATE` time from the shard log for the gate's exemption.
   - Verify QPF, run `supervise.py <suite> --scale-factor 0.1 --reuse-loaded`, and verify QPF again.
6. If every SF 0.1 record validates, repeat step 5 at SF1 on a newly created database on each host.
7. Retain each scale's records under `benchmarks/olap-release/results/`, with host provenance and no deployment identifiers. Then terminate the hosts, delete the security group and record the cost.
