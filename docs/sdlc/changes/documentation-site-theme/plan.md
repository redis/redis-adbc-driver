# Plan: Redis styling for the documentation website

Date: 2026-12-08. Source: `b6272632`. Status: implementation.
Requestor: repository user. PR: [#897](https://github.com/redis/redis-adbc-driver/pull/897).

1. Add `site-docs/theme/` (`main.html`, `404.html`, `css/redis.css`) and set
   `theme.custom_dir` in `mkdocs.yml`.
2. Wrap tables and mark prose columns in `scripts/docs_hooks.py`.
3. Extend `scripts/check_docs.py` to require the stylesheet and table wrappers.
4. Add `site-docs/**` to the documentation workflow's path filters so theme-only
   changes build and deploy.
5. Fix the homepage ScrollSpy error with `js/scrollspy-ids.js`. First add a
   checker rule that fails on the unfixed homepage.
6. Build locally and inspect phone, tablet, desktop and wide layouts in light
   and dark modes. Record the results in [validation](validation.md).

Not in scope: replacing MkDocs or its theme, Redis logo assets and a user
light/dark toggle.
See [intent](intent.md) and [specification](spec.md).
