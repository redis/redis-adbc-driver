# Implementation and verification

1. Store descriptions in `mkdocs.yml` and render them in the theme. Add an
   XML sitemap link to the footer.
2. Extend `scripts/check_docs.py` to enforce description coverage, correct
   canonicals, and the sitemap anchor. Pass the same Pages URL to the checker
   and build. Document Search Console and host-root discovery.
3. Allow production deployments to publish the optional Search Console
   verification tag on the homepage.
4. Run the strict MkDocs build and site checker for the default project URL
   and a simulated custom domain with a test verification value.

On 2026-12-17, both local builds passed with 46 pages. The checks covered
descriptions, canonical URLs, sitemap membership, and local links, including the
sitemap anchor. Search Console requested ownership verification for the live
URL-prefix property. Deployment, ownership verification, and sitemap
submission are pending.

The user supplied the verification value for `mkdocs.yml`. A strict build and
site check verified the configured value on the homepage only. A second build
verified that a test deployment variable overrides it.

[Intent](intent.md) · [Specification](spec.md)
