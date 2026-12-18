# Project defaults

Read [CLAUDE.md](CLAUDE.md) for repository commands and invariants.

- The Redis driver defaults to live mode. Run OLAP workloads and benchmarks in explicitly configured managed mode; preserve separately labeled live/unmanaged mode comparisons and historical settings.
- Any feature that makes queries faster in a benchmark must automatically be enabled in the `fastest` profile, without a separate opt-in. Preserve correctness and supported-environment invariants; record the benchmark evidence and measured tradeoffs.
- Focus the README performance section on OLAP (SSB, TPC-DS and TPC-H) and bulk ingestion. Compare live, unmanaged and managed Arrow modes with a native Redis client and PostgreSQL. Keep every comparison visible, marking missing measurements explicitly, and do not mix incompatible settings or timing boundaries. Keep OLTP inserts and point reads in a separate Markdown report linked from the README.
- Submit every GitHub issue with at least one existing repository label. When using the CLI or API, include labels in the creation request; do not submit an unlabeled issue and label it afterward.
- In the pull request description, use `Closes #<issue>` for each GitHub issue the pull request fully resolves. Use `Tracks #<issue>` for partial work.
- Develop and run Redis Software tests with **Redis Software and active, verified 4x QPF**. Use `make -C go redis-up`; verify effective configuration before tests.
- Run ClickBench only on Redis Software with verified 4x QPF, never Redis Community. For repeat query runs, restore a verified compatible full-scale backup; do not reload unless loading performance is explicitly requested.
- Default 100-million-row ClickBench reruns to Redis Software Flex in Flex mode (`adbc.redis.flex=true`) with verified 4x QPF. Verify driver support and backup compatibility first; an unsupported Flex build is a blocked rerun, not permission to substitute RAM or Redis Community.
- Do not support or test Valkey, AWS ElastiCache, or GCP Memorystore.
- Before provisioning AWS EC2 instances or related resources, consult and follow the current company naming and ownership-tagging policy. Apply required tags in the creation request; if the policy cannot be verified, stop before provisioning. Keep the internal policy reference, owner values and approval records private.
- Keep historical results labeled by their actual server and settings. Keep operational artifacts, infrastructure identifiers, credentials, and license files private.

- Use Redis-style `ARROW.*` command names consistently in calls, capability discovery, refusal matching, generated functions, tests and active docs. Preserve old names only in historical evidence.
