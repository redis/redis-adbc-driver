# Validation: Redis styling for the documentation website

Date: 2026-12-08. Base: `b6272632`. Status: local checks passed.

Before (live site, MkDocs stock theme, measured in the in-app browser):
the ecosystem comparison page was 1,767 px wide in a 1024 px window because
its 10-column tables were 1,195 px or wider in a 720 px column. In a 375 px phone
viewport, the compatibility page was 431 px wide. The page container stopped
growing at Bootstrap's fixed breakpoint widths.

Local checks with MkDocs 1.6.1 (installed offline from the local uv cache,
because the sandbox cannot reach PyPI):

- `scripts/prepare_docs.py`: staged 45 pages.
- `python -m mkdocs build --strict`: passed.
- `python scripts/check_docs.py`: passed, including the new stylesheet and
  table-wrapper checks. Rebuilt and checked with
  `DOCS_SITE_URL=https://docs.example.org/driver/`: passed; the 404 page linked
  `/driver/css/redis.css`. Restored the default URL and rechecked.
- Negative check: with the table-wrapper hook disabled, the checker failed for
  unwrapped tables on `index.html`, `docs/compatibility/` and other pages.
  The hook was restored before the final build.
- Browser sweep of all 45 pages and `404.html` at 375, 768, 1024 and 1600 px
  (184 loads): no document was wider than its viewport. Every page linked
  `css/redis.css`, and every content table was inside `table-wrapper`.
  Locally, the 404 page links prefix-absolute `/redis-adbc-driver/` assets,
  so only its markup was checked, not its styling.
- Visual checks: phone, tablet with the collapsed menu, 1024 px (header on one
  row) and 1600 px layouts in light mode; driver reference in dark mode.
  Wide tables scroll inside their frame with edge shadows; sidebar contents
  scroll independently.
- `git diff --check`: passed.
- After rebasing onto `dd3fbd25`, the strict build and `check_docs.py` passed again
  for the updated pages. PR: [#897](https://github.com/redis/redis-adbc-driver/pull/897).
- Redis/driver tests: not run; no driver behavior changed.

Homepage script error (pre-existing):

- Before the fix, the homepage logged `'#1-build-and-install' is not a valid
  selector` from Bootstrap's ScrollSpy, and then `base.js` failed with
  `Cannot read properties of undefined (reading '191')`. Keyboard shortcuts,
  sidebar highlighting and table classes were never set up. No other page has
  digit-leading heading IDs.
- Failing case first: the new checker rule failed only on `index.html`
  (`heading #1-build-and-install breaks Bootstrap ScrollSpy unless
  js/scrollspy-ids.js loads before js/base.js`). It passed after the fix.
- After the fix, the homepage logged no errors. Shortcut keys were populated,
  and the `n` key opened the next page. Scrolling to `#1-build-and-install`
  highlighted that sidebar entry, and ancestors were shown as context.
- On the homepage, setup, driver reference and ecosystem pages, the replaced
  lookup produced the same sections as an escaped-selector lookup (8 to 63 per
  page), and its keys matched the observed IDs. On all 45 pages, `base.js`
  completed, a ScrollSpy instance existed and content tables had their classes.
- Upstream: Bootstrap 5.3.9 (latest 5.x, 2026-11-11) still calls
  `SelectorEngine.findOne(decodeURI(anchor.hash))`. 6.0.0-alpha.2 resolves sections
  with `getElementById`. Remove the script once the theme ships such a release.

Not checked: Safari and Firefox rendering, the deployed Pages site, and Google
Fonts availability for readers who block third-party fonts. Those readers get the
listed system font fallbacks. See [plan](plan.md).
