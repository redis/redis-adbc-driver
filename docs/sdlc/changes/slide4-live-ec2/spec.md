# Spec

Status: EC2 validation, slide update and publication checks complete; human review pending.

Freeze main 47040563dd51f3c4b7f18a0b032516d58333ff04. One dedicated m7g.2xlarge, Redis Software RAM, one 4-GiB noeviction primary, active verified 4x QPF, six Search workers, mnp/32, TLS/RESP3. Server CPUs 0-3/16 GiB, client 4-7/4 GiB/GOMAXPROCS=4. Four modes, 1K x 4 point fixture, deterministic synthetic 100K x 105 fetch and 10K x 105 inserts. One warmup per mode/case; three point and insert rounds, six scan rounds. Require 60 validated trials and 512 exact typed point outputs; no failed or incomplete evidence as success. Preserve actual source, source hashes, timing boundaries, raw/private receipt separation and ownership cleanup. Old source fixture bytes and resource profile differ, so November 18 is historical context only.

Related: [intent](intent.md), [spec](spec.md), [plan](plan.md).
