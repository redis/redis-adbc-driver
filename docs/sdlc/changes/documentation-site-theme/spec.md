# Specification: Redis styling for the documentation website

Date: 2026-12-08. Source: `b6272632`. Status: implementation.
Requestor: repository user. PR: [#897](https://github.com/redis/redis-adbc-driver/pull/897).

Keep MkDocs 1.6.1 and its built-in `mkdocs` theme; add no dependency.
`theme.custom_dir: site-docs/theme` supplies `main.html`, `404.html` and
`css/redis.css`. The custom directory is outside the staged `docs_dir`, so
the publication list and artifact checks are unchanged.

- Theme: midnight `#091a23` header, Redis red `#ff4438` accent, text links in
  `#d52d1f` (light) or `#ff7a6e` (dark), Space Grotesk text, Space Mono
  navigation and Geist Mono code, loaded from Google Fonts. Existing automatic
  light/dark mode follows the reader's system setting.
- Layout: the header and page fill the window up to 1600 px. On wide screens the
  page-contents sidebar is a fixed 17.5 rem and scrolls independently. Running
  text keeps a 56 rem measure, while tables and code use the full column.
  Between 992 and 1399 px, header actions show icons only so the header stays
  on one row. The `Performance and partitioning` menu is renamed `Performance`.
- Tables: a Markdown tree processor in `scripts/docs_hooks.py` wraps each table
  in `div.table-wrapper`, which scrolls horizontally with edge shadows. Header
  cells have a 6 rem minimum width; columns averaging at least 60 characters
  per body cell are marked `col-prose`, with a 15 rem minimum (12 rem below
  576 px). Styling does not depend on the theme's JavaScript table classes.
- The README's usage-analytics pixel still loads but no longer appears as a
  framed image.
- ScrollSpy: Bootstrap 5.3.2 (bundled by MkDocs 1.6.1; the 5.3.9 source is the
  same) builds a CSS selector from each sidebar link and throws on IDs that
  start with a digit. The README's numbered steps produce such IDs. `main.html`
  repeats the theme's `scripts` block and loads `js/scrollspy-ids.js` between
  Bootstrap and `base.js`. That script replaces only ScrollSpy's section
  lookup with `getElementById`, keeping Bootstrap's map keys. Bootstrap
  6.0.0-alpha.2 uses the same lookup. Heading IDs stay unchanged, so existing
  links such as `README.md#3-load-the-sample-dataset` keep working on GitHub
  and on the site.

Acceptance: strict build and `scripts/check_docs.py` pass. The checker also
rejects any page without `css/redis.css`, with an unwrapped content table, or
with a digit-leading heading ID unless `scrollspy-ids.js` loads between
Bootstrap and `base.js`. Every page finishes `base.js` without errors.
At 375, 768, 1024 and 1600 px, no page is wider than the viewport, and both
color modes are readable.

See [intent](intent.md), [plan](plan.md) and [validation](validation.md).
