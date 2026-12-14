# Plan

2026-12-05 (UTC); see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/flex-uri-suite.sh`, `go/Makefile` (`test-flex-uri`); `go/flex-setup.sh` (retried bootstrap state).
- `scripts/flex_uri_suite.py`, `scripts/flex_uri_known_failures.txt`, `scripts/test_flex_uri_suite.py`.
- `.github/workflows/flex-uri-suite.yml`; `release.yml` (the gate); `test.yml` (the checker's unit test in `helpers`, and its paths).
- Docs: `docs/driver-reference.md` (the ordinary suite in Flex mode), `docs/redis-flex.md`, `docs/sdlc/release.md`, `CLAUDE.md`.

## Order

1. Write the checker and its unit tests; run them, and Test's other helper tests.
2. On the issue's EC2 host (m7i.4xlarge, x86_64), run the runner on `main` before #850 (`7706e8fc`) to validate it and get a baseline. Then run this branch, on `main` `1b995195`, on the first idle EC2 host with a fresh fixture of the size the runner now requires.
3. Fix or list each failure: a test bug is fixed here; a driver bug is listed with its issue.
4. Open the pull request; its own trigger runs the workflow on GitHub's amd64 runner. Record both in [validation](validation.md).
5. Terminate the host.
