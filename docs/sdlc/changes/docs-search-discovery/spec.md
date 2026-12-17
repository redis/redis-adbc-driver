# Documentation search metadata

Every published guide must render exactly one nonempty, unique meta description
from the MkDocs configuration. The homepage uses the site description. The 404
page is outside the set of published guides.

Every published page must link to the deployed XML sitemap in a regular HTML
anchor. Its URLs must match the published canonical URLs. The deployment build
and checker must share the base URL supplied by GitHub Pages. On a custom
domain deployed at the host root, the generated robots file also advertises
the sitemap there.

The GitHub Pages project URL requires Search Console submission or a sitemap
directive published by the organization at the shared host root. The publishing
guide records both routes. The homepage renders the configured Search Console
verification tag. The production workflow accepts an optional
`GOOGLE_SITE_VERIFICATION` repository variable to override its value.

[Intent](intent.md) · [Implementation and verification](plan.md)
