# Spec

2026-12-07; see [intent](intent.md) and [validation](validation.md).

## CI

`.github/workflows/analytics.yml` runs on pull requests that change `analytics/**` or the workflow, and by hand. It uses `ubuntu-24.04-arm` with Python 3.12, the Lambdas' architecture and runtime, and deploys nothing. Steps:

1. Install `analytics/requirements.lock` with `pip --require-hashes --no-deps`. Then `pip install --dry-run --no-index -r analytics/requirements.txt` fails unless the installed pins satisfy the ranges.
2. Build the Lambda package twice with `package-serverless.sh` and `cmp` the zips. This proves only that builds of one checkout are identical, not that they match the deployed zip (see [validation](validation.md)).
3. `node --test analytics/test_dashboard.cjs`.
4. `terraform fmt -check -recursive` on `analytics/deploy/terraform`, then `init -backend=false -lockfile=readonly` and `validate` on the root module, which includes `serverless/`. No backend, state or credentials are used, and the committed provider lock must already cover the provider.
5. `make -C go redis-up`: the authenticated TLS Software database with verified 4x QPF that other CI jobs use, with `REDIS_URI` and `SSL_CERT_FILE` exported. Then run every `analytics/test_*.py` with `ANALYTICS_TEST_REDIS_URL=$REDIS_URI`, under `pipefail`. The step fails if any test reports `skipped`. `make redis-down` always runs afterwards.

## Dependencies

`analytics/requirements.lock` pins the nine packages recorded for the deployed package (boto3 and botocore 1.44.7, dnspython 2.9.2, redis 8.1.0, s3transfer 0.19.3, jmespath 1.1.0, urllib3 2.8.0, python-dateutil 2.9.0.post0, six 1.17.0), with sha256 hashes. They were resolved by `uv pip compile` from `requirements.txt`, with those versions as constraints, for Python 3.12 on `aarch64-manylinux2014`. Its header gives the command. `package-serverless.sh` installs only the lock (`--require-hashes --no-deps`). `requirements.txt` keeps its ranges for local use and the lock's range check.

## Alarms

The `serverless` module has `alarm_actions` (`list(string)`, default `[]`, not nullable), which the root module passes as `serverless_alarm_actions`.
- The existing `worker_errors` alarm (refresh, `<name>-summary-errors`) uses it for `alarm_actions` and `ok_actions`. Its name and address are unchanged.
- The new `function_errors["api"]` and `function_errors["downloads"]` alarms (`<name>-api-errors`, `<name>-downloads-errors`) use the same metric, period, threshold and missing-data treatment, and the same actions.
- An empty list keeps today's behavior: the alarms show in CloudWatch only.

## Risks

- The new `make redis-up` step pulls the Redis Software image and starts a cluster on each analytics pull request, a few minutes.
- `hashicorp/setup-terraform@v3` installs the latest Terraform. The root module needs at least 1.10.
- A new lock changes the package; the lock's header says so.
