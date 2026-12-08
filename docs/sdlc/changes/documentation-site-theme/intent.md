# Intent: Redis styling for the documentation website

Date: 2026-12-08. Source: `b6272632`. Status: implementation.
Requestor: repository user. PR: [#897](https://github.com/redis/redis-adbc-driver/pull/897).

The published site at <https://redis.github.io/redis-adbc-driver/> used MkDocs'
stock blue theme, so it did not look like a Redis site. Its layout was capped at
Bootstrap's fixed breakpoint widths, so it did not use wide windows. Wide
tables overflowed the content column and widened the whole page: on a 375 px
phone the ecosystem and compatibility pages became 431 px wide. On a 1024 px
desktop, the 10-column ecosystem tables made the page 1,767 px wide. Readers
had to scroll the entire page sideways. On the homepage, a script error also
disabled keyboard shortcuts and the sidebar's current-section highlight.

Give the site Redis colors and typography. Let the layout follow the window
width and keep every table inside the content column. Markdown content, page
selection, URLs and publication scope stay unchanged. No driver behavior or
Redis tests change.

See [specification](spec.md) and [plan](plan.md). Earlier site work:
[documentation website](../documentation-site/intent.md).
