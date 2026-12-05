# Spec

2026-12-05 (UTC); see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Runner: `go/flex-uri-suite.sh [OUT_DIR]`

1. Runs `flex-setup.sh`, which starts or reuses the dedicated fixture (its ownership checks apply) and gates on 4x QPF. A new fixture gets 2 GiB with 512 MiB in RAM (`FLEX_MEMORY_MB` and `FLEX_RAM_MB` default to those here; they apply only when the database is created).
2. Relies on `flex-setup.sh` to install and verify the fixture CA's certificate as the management API's as well as the proxy's (since `13b16454`). The ACL and RBAC tests verify the API with `SSL_CERT_FILE`.
3. Records the database's and nodes' API facts in `database.json` and `nodes.json`, and fails unless the shared `software_qpf_4x_ready` gate passes and the database has `bigstore`, `bigstore_version` 2, `search_on_bigstore` and noeviction. It also fails when `bigstore_ram_size` is below 512 MiB, saying to remove the fixture: Search on disk reserves a 3 MB write buffer for each index within 60% of the database's RAM, so the 256 MiB default fits about 51 live indexes. The suite reached 51 while the indexes of dropped tables were still being reclaimed, and index creation then failed (`SEARCH_DISK_CREATION ... write-buffer budget exceeds Search disk maximum memory`) for the tests that ran in that window.
4. Exports `REDIS_URI` (the fixture's TLS ACL-user URI), `SSL_CERT_FILE`, `REDIS_SOFTWARE_API`, `REDIS_SOFTWARE_CONTAINER`, `SOFTWARE_ADMIN_USER`, `SOFTWARE_ADMIN_PASSWORD` and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` (the API showed noeviction), and unsets `REDIS_FLEX_URI`, `REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_CLUSTER_URI`, `REDIS_SNAPSHOT_FLEX` and `REDIS_ADMIN_URI`. It writes them to `test.env` (mode 600) for rerunning one test.
5. Builds the root package's test binary and runs it once through `go tool test2json` with `-test.count=1` and `-test.timeout=${GO_TEST_TIMEOUT:-150m}` (whole runs took 70 to 90 minutes on an EC2 m7i.4xlarge; the job's limit is 200 minutes). One package, so `-p 1` holds. `GO_TEST_RUN` and `GO_TEST_SKIP` pass `-test.run` and `-test.skip`.
6. Its exit status is the checker's.

`make -C go test-flex-uri` runs it.

`flex-setup.sh` now reads the bootstrap state until the API answers, and asks an idle node to create the cluster then, as `software-setup.sh` does. The container's healthcheck accepts any HTTP reply, a 503 included, so a single read right after `docker compose up --wait` could find no state, never request the cluster, and time out. A loaded EC2 host starting three fixtures at once hit this; a cold CI runner can too.

## Checker: `scripts/flex_uri_suite.py check LOG --known FILE`

- A leaf failure is a failed test with no failed subtest.
- `scripts/flex_uri_known_failures.txt` lists one leaf test per line by its full name, then the reason with its open bug. A name listed twice, or a line without a reason, is an error.
- The check passes only if the leaf failures are exactly the listed tests. It fails on:
  - an unlisted failure;
  - a listed test that passed, was skipped or didn't run (with `--partial`, set by `GO_TEST_RUN` or `GO_TEST_SKIP`, a listed test that didn't run is ignored);
  - a test without a result, any `panic: ` line (go test's timeout is one), a log without a package result, and a package failure without a failed test.
- `--summary` writes a Markdown summary: counts, unexpected failures with the last 8 lines of their output, stale entries, expected failures, panics. The log also gets up to 200 output lines of each unexpected failure.
- `--results` writes names, outcomes, elapsed times and the verdict's lists as JSON, without test output.

`scripts/test_flex_uri_suite.py` covers each rule on synthetic logs and parses the repository's list. Test's `helpers` job runs it.

## Workflow: `.github/workflows/flex-uri-suite.yml`

- One job on `ubuntu-24.04` (amd64), the architecture of the EC2 validation runs, with a 150-minute limit. It checks out `inputs.ref` or the event's commit and sets up Go from `go/go.mod`.
- Triggers: nightly (`27 10 * * *`) on `main`; `workflow_dispatch` (any branch, optional `skip`); pull requests that change the workflow, the runner, `flex-setup.sh`, `software-qpf.sh`, `compose.yaml`, `flex_harness_test.go`, the checker, its test or the list; and `workflow_call` with `ref` and `skip`.
- At a ref without `go/flex-uri-suite.sh` (an older release tag) it runs nothing and succeeds with a notice.
- It runs the checker's unit tests, then the runner. The summary goes to the job summary. The artifact holds `results.json`, `database.json` and `nodes.json` only, never test output, credentials or the test binary, like Test's sanitized Go inventories. On failure it prints the last 500 lines of the Software container's log. It always removes the fixture.

## Release gate

`release.yml`'s `flex-uri-suite` job calls the workflow with the release tag (or the dispatched `tag`) and the dispatch's `skip` pattern, for release and dispatch events only. `upload` needs it to succeed, with the other gates. Pull requests and nightly runs of Release binaries don't call it; the suite's own triggers cover them.

## Known failures at this change

On `main` `1b995195` (#850 fixed #828, #829 and #830), one test is listed: `TestSQLTagLongValues`, the upstream Search on Flex TAG indexing defect. `TestSQLAlterType` failed on a Flex database because its attribute helper counted Flex mode's TAG key mirrors (#823) as columns. That is a test bug. This change fixed it first; `main` then fixed it in `13b16454`, which now expects the mirrors in Flex mode, and the rebase kept `main`'s fix.

## Risks

- The job depends on the Software image's `latest` tag, its trial license and a GitHub runner's resources. #850's record saw index creation refused for about 70 s after a large DROP, and a shard crash, on its EC2 hosts. Any such failure fails the job; it is investigated, not retried automatically or listed as flaky.
- 512 MiB of RAM fits about 100 live indexes. A suite that holds more at once fails the same way, with failures that move between runs. The fix is a larger fixture, not a listed failure.
- A release now waits for this job: the suite took 70 to 90 minutes on an EC2 m7i.4xlarge, and a hosted runner can be slower. A run by hand with `skip` can exclude a test that is wrong at a tag.
