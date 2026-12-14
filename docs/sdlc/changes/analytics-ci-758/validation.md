# Validation

2026-12-07, on `main` `4a641e2f`; see [intent](intent.md) and [spec](spec.md).

## Environment

The workflow's steps ran by hand on a dedicated EC2 m7i.4xlarge (Ubuntu 24.04, x86_64, us-west-2), which also ran #862's tests. The workflow itself uses arm64 runners. Tools there: Python 3.12.3 with uv, Node 18.19.1 (Ubuntu), Terraform 1.17.3 (HashiCorp's apt repository).

The local Mac can reach neither PyPI's file host nor the Terraform registry (the managed network allowlist), so it ran only `node --test analytics/test_dashboard.cjs` (Node 26.12.0: 8 passed) and `terraform fmt -check -recursive` (clean).

## Results

- **Lock.** `pip install --require-hashes --no-deps -r analytics/requirements.lock` succeeded. `pip freeze` lists exactly the nine pinned versions. `pip install --dry-run --no-index -r analytics/requirements.txt` found every requirement already satisfied.
- **Package.** Two builds gave byte-identical zips (sha256 `e66b5afab0b2342ca177bad335c6b8ad563ad08d3302eb3e29b070551d787888`), containing the nine pinned distributions. This was not compared with the deployed zip, which is not in the repository; the collector's source has also changed since that deployment.
- **Dashboard.** 8 tests passed, none skipped.
- **Terraform.**
  - `fmt -check -recursive` was clean.
  - `init -backend=false -lockfile=readonly` followed by `validate` first failed. The committed `.terraform.lock.hcl` had an `h1` checksum only for the platform it was created on, and a read-only lock can't add one for Linux.
  - `terraform providers lock -platform=darwin_arm64 -platform=linux_amd64 -platform=linux_arm64` added two `h1` lines. The version (6.73.0), the constraint and the `zh` hashes are unchanged.
  - With that lock, a fresh copy passed `init -backend=false -lockfile=readonly` and `validate` ("The configuration is valid"), with the new alarm variable and resources, and the lock was left unchanged.
- **Collector tests.** `make -C go redis-up` started a 3-shard Redis Software database (Redis 8.8.0, `software-setup.sh`'s 4x QPF gate passed). All 29 tests passed in 1.95 s with `ANALYTICS_TEST_REDIS_URL` set to its `REDIS_URI`, none skipped. Without the URL, 14 tests report `skipped`, so the workflow's skip check would fail.
- `make redis-down` removed the fixture.

## Not run

- The workflow on GitHub (it runs on this pull request).
- `terraform plan` or `apply`: those need the private backend and operator settings. The alarm changes take effect only when an operator applies them.
