# Docker authentication CI follow-up

Date: 2026-12-16. Starting commit: `97319d64`.
PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174).
Request: repair Docker Hub authentication and rerun CI until green.
See the [plan](plan.md) and [previous CI findings](ci-follow-up.md).

## Problem and contract

Hosted CI rejected public Redis Software, BuildKit and Python image pulls with
incorrect-credential errors and a failed-login rate limit before tests started.
These workflows have no Docker Hub login step, require no private image access,
and use GitHub-hosted Linux runners. Do not replace Redis Software, change image
sources, disable TLS, bypass tests, expose credentials or alter repository secrets.

Use a fresh job-scoped Docker config for public pulls before the first Docker or
Buildx operation. Do not read, overwrite or delete the runner/user's existing
Docker config or credential helpers. Set the independent DOCKER_AUTH_CONFIG
overlay to an empty auth map too. Put an explicit empty Hub entry in config.json:
Docker's LoadDefaultConfigFile otherwise discovers a native helper when the auth
map is completely empty. No login credential is stored in the generated config.

The composite action is self-contained and loaded from github.workflow_sha in
release/Flex jobs that can select historical source refs. Tests and images retain
their existing gates. The action applies only to the public-image jobs identified
in its workflow regression test; it is not an authenticated private-registry login.

References: [Docker CLI configuration](https://docs.docker.com/reference/cli/docker/),
[default helper discovery](https://github.com/docker/cli/blob/master/cli/config/config.go),
[auth-file and environment overlay](https://github.com/docker/cli/blob/master/cli/config/configfile/file.go),
and [GitHub-hosted public image limits](https://docs.github.com/en/actions/reference/limits).

## Verification

- Three regression tests passed: ambient credentials and config preservation,
  actual Docker CLI helper avoidance without network/daemon calls, and required
  workflow/job placement before image pulls.
- An isolated generated config successfully inspected public manifests for the
  unchanged redislabs/redis:latest, moby/buildkit:buildx-stable-1 and
  python:3.14-slim images without credentials.
- Existing parallel-workflow tests passed (6 tests); distribution checks passed.
- Actionlint on all four modified workflows passed. Python syntax and diff checks
  passed. No Redis server tests or performance benchmarks were run for this
  credential-only change; the Software/QPF test gates themselves are unchanged.
- Hosted execution/retries and the final PR check status are recorded in the PR.
  Local checks alone do not establish that a hosted rerun is green.


## Subsequent hosted findings

The `9f07558a` run passed Docker image setup, the worker-memory job, helper and
Python integration checks, and both Linux release builds. The separate Linux
wheel-client reusable jobs still inherited their own ambient credentials: job
environment isolation does not propagate across workflow/job boundaries. Apply
the same action in each Linux wheel-client job, loading it from workflow_sha for
historical-ref compatibility; leave native macOS jobs alone. Extend the placement
regression test to cover this called workflow as well.

The now-running driver job next exposed two CPU C Device binding tests using the
old implicit managed default. Centralize explicit managed database options in the
active GPU-query benchmark harness and use them in its runner, loader, native C
fixture and public-manager binding fixture. CUDA capability gates are unchanged;
no GPU or performance result is claimed. Local Software validation passed 29
device tests with 10 existing hardware/platform skips, and 7 runner tests with
one CUDA skip.

Audit of the following driver steps also reproduced the stock PostgreSQL catalog
reflection script's managed-constraint fixture refusal. Select managed mode there
and in the conditional partition smoke producer/worker options. Stock reflection
then passed, as did the exact-schema/value 1,000-row partition smoke in all four
requested partition/worker configurations. These checks ran on the owned Software
8.8.0 three-shard verified 4x QPF fixture. Images, ACLs, ownership semantics,
existing assertions and capability gates are unchanged.
