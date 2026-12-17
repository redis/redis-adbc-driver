# Documentation website

This website is generated from the repository's Markdown files using MkDocs.
The public guides selected in `mkdocs.yml` become individual HTML pages with
navigation, site search, canonical URLs, page-specific descriptions and an XML
sitemap linked from the footer. Other repository files are linked on GitHub.

## Preview and check locally

From the repository root:

```sh
python3 -m venv /tmp/redis-adbc-docs
/tmp/redis-adbc-docs/bin/pip install -r requirements-docs.txt
/tmp/redis-adbc-docs/bin/python scripts/prepare_docs.py
/tmp/redis-adbc-docs/bin/python -m mkdocs build --strict
/tmp/redis-adbc-docs/bin/python scripts/check_docs.py
/tmp/redis-adbc-docs/bin/python -m mkdocs serve
```

After editing the original Markdown, rerun `prepare_docs.py` to update the staged
sources. To publish a guide, add it to `nav` and add a unique search snippet
summary under `extra.page_descriptions` in `mkdocs.yml`. The homepage uses
`site_description`.
The staging step copies only those Markdown files. It does not copy development
records, logs, license files, deployment configuration or benchmark artifacts.
Review every new page for public suitability before adding it.

## Styling

The site uses MkDocs' built-in theme with Redis styling from `site-docs/theme/`:
`main.html` adds the fonts and stylesheet, and `css/redis.css` holds the colors,
layout and table styles. Light and dark modes follow the reader's system setting.
The build hook in `scripts/docs_hooks.py` wraps every Markdown table in a
`table-wrapper` element, so a wide table scrolls sideways within the page.
It also gives text-heavy columns a wider minimum width. `js/scrollspy-ids.js`
lets the sidebar's section highlighting handle heading IDs that start with a
digit, such as the README's `#1-build-and-install`. The bundled Bootstrap would
otherwise stop the theme's script on that page. `check_docs.py` fails if a page
is missing the stylesheet, contains an unwrapped table, or has such a heading
without that script loading before the theme's `base.js`. After changing the
theme, check narrow and wide windows in both color modes.

## Publish on GitHub Pages

1. In repository **Settings → Pages → Build and deployment**, select
   **GitHub Actions** as the source.
2. Merge the documentation workflow to `main`. It builds and checks the site,
   then deploys it to GitHub Pages. Subsequent documentation changes publish
   automatically after merging. Pull requests build and check without deploying.
3. The default URL is <https://redis.github.io/redis-adbc-driver/>. When Pages
   supplies a custom-domain URL, the workflow uses it for canonicals and sitemap.

The build job has read-only repository permissions. Only the deployment job
receives Pages and identity-token write permissions.

## Google discovery

The **XML sitemap** link in the footer gives readers and crawlers a direct link
to the deployed sitemap. For the default GitHub Pages project URL, add or select
the URL-prefix property `https://redis.github.io/redis-adbc-driver/` in
[Google Search Console](https://search.google.com/search-console/about). A
verified owner can submit `sitemap.xml` under **Sitemaps** and check its
processing status there. If Search Console asks for ownership verification,
choose **HTML tag**. Set the tag’s `content` value under
`extra.google_site_verification` in `mkdocs.yml` or override it with the
repository Actions variable `GOOGLE_SITE_VERIFICATION`. Deploy the
documentation and choose **Verify** in Search Console. Keep the tag published
for later verification checks. Use **URL Inspection** to check indexing for the
homepage and key guides.

Google looks for `robots.txt` at the host root. The project’s generated file
lives under `/redis-adbc-driver/` on the shared host. A maintainer who controls
`https://redis.github.io/robots.txt` can add a `Sitemap:` line with the full
project sitemap URL. For a deployment at the root of a custom domain, the
generated `robots.txt` already publishes that directive at the host root.

See [Google's sitemap submission guidance](https://developers.google.com/search/docs/crawling-indexing/sitemaps/build-sitemap)
and [GitHub's Pages workflow documentation](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages).
