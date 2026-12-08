# Validation

Date: 2026-12-08. Source: `b627263` plus this change. Author: Claude Code;
agent verification is not human approval.
[Intent](intent.md), [specification](spec.md), [plan](plan.md).

| Check | Result |
|---|---|
| `python scripts/prepare_docs.py` | Staged 45 public pages |
| `python -m mkdocs build --strict` (mkdocs 1.6.1) | Passed, no warnings |
| `python scripts/check_docs.py` | Verified 45 HTML pages, local links/assets, canonicals, sitemap, search and publication scope |
| First two fenced `sql` blocks of `docs/duckdb.md` against `b627263` | Identical |
| Built `docs/duckdb/index.html` anchors | `choose-an-extension`, `redis_adbc`, `adbc_scanner`, `partitioned-reads-from-read_only-attachments` present; the last is the only inbound `duckdb.md#` link (`upstream-submissions/status.md`) |
| `git diff --check` | Clean |

Not run: `python/scripts/check_integration_guide.py duckdb`, which needs a live
Redis database and downloads `adbc_scanner`. Its SQL input is unchanged.
