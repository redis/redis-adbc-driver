# Saved-workflow verification on EC2

A separate SSB SF 0.1 fixture exercised the saved bootstrap and public controller
collector on an already owned EC2 host. All 13 queries passed on all four engines,
including all 208 warm-up/timed outputs. The public collector verified the SSM
archive length/SHA-256, postflight active 4x QPF and RESP3/TLS, and generated these
files. This run is excluded from the primary performance summary because the
original Software server was still resident on this workflow-check host.

The first bootstrap attempt exposed an HTTP method error in its memory resize
request (POST instead of PUT). The saved script was corrected, then resumed from
the already-completed build/fixture stage; all remaining setup and benchmark
stages completed. Provisioning request/ownership boundaries have offline tests;
this check reused an existing owned host instead of provisioning another fleet.
The public controller also performed the final owned-host termination.

The failed setup's operational logs/configuration remain private. No source
scale above SF 0.1 was benchmarked; SSB's date-only generation restores its fixed
calendar independently of fact-table scale.
