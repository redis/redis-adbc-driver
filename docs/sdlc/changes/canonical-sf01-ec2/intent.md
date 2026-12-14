# Canonical dependency SF 0.1 EC2 rerun

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: all benchmarks, validation and cleanup complete; publication CI and maintainer review are tracked in the associated PR.

After merged driver PR #892, rerun SSB, TPC-H and TPC-DS at SF 0.1 on AWS EC2 using canonical go-redis, Redis Software RAM and active verified 4x QPF. Validate every complete result against the independent reference and compare with the previous #888 experimental candidate. Save reproducible scripts and sanitized evidence to GitHub.

Source: `dd3fbd250505535aef617e840359c76d06d51542`. The historical study remains immutable. No SF 1 or SF 10 and no new implementation optimization are included. See [spec](spec.md) and [plan](plan.md).
