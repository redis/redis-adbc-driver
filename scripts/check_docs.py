"""Verify the built site's links, indexing metadata, and publication boundary."""

import json
import os
import re
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import unquote, urljoin, urlsplit
import xml.etree.ElementTree as ET

import yaml

from prepare_docs import ROOT, pages

# "#1-build-and-install" is not a valid CSS selector. Bootstrap 5.3.2's
# ScrollSpy builds selectors from sidebar links and throws on such IDs, which
# stops the theme's base.js unless the site's lookup fix loads first.
SELECTOR_UNSAFE_ID = re.compile(r"-?[0-9]")
SCROLLSPY_ORDER = ("js/bootstrap.bundle.min.js", "js/scrollspy-ids.js", "js/base.js")
FLIGHT_DOCS_PREFIX = "https://redis.github.io/redis-apache-arrow-flight/docs/"


class Page(HTMLParser):
    def __init__(self, text):
        super().__init__()
        self.links = []
        self.anchor_links = []
        self.descriptions = []
        self.google_verification = []
        self.canonical = None
        self.noindex = False
        self.scripts = []
        self.heading_ids = []
        self.stylesheets = []
        self.unwrapped_tables = 0
        self.div_depth = 0
        self.main_depth = None
        self.previous = None
        self.feed(text)

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag == "link" and attrs.get("rel") == "canonical":
            self.canonical = attrs.get("href")
        if tag == "link" and attrs.get("rel") == "stylesheet":
            self.stylesheets.append(attrs.get("href", ""))
        if tag == "a" and attrs.get("href"):
            self.anchor_links.append(attrs["href"])
        if tag == "meta" and attrs.get("name") == "description":
            self.descriptions.append(attrs.get("content", ""))
        if tag == "meta" and attrs.get("name") == "google-site-verification":
            self.google_verification.append(attrs.get("content", ""))
        if tag == "meta" and attrs.get("name") == "robots":
            self.noindex |= "noindex" in attrs.get("content", "").lower()
        if tag == "script" and attrs.get("src"):
            self.scripts.append(attrs["src"])
        if tag in {"h1", "h2", "h3", "h4", "h5", "h6"} and attrs.get("id"):
            self.heading_ids.append(attrs["id"])
        if tag == "div":
            self.div_depth += 1
            if attrs.get("role") == "main":
                self.main_depth = self.div_depth
        # Content tables must scroll inside their wrapper rather than widen the page.
        if tag == "table" and self.main_depth is not None:
            tag_before, attrs_before = self.previous or ("", {})
            if tag_before != "div" or "table-wrapper" not in (attrs_before.get("class") or "").split():
                self.unwrapped_tables += 1
        for attribute in ("href", "src"):
            if attribute in attrs:
                self.links.append(attrs[attribute])
        self.previous = (tag, attrs)

    def handle_endtag(self, tag):
        if tag == "div":
            if self.div_depth == self.main_depth:
                self.main_depth = None
            self.div_depth -= 1


def loads_in_order(scripts, names):
    positions = []
    for name in names:
        matches = [index for index, src in enumerate(scripts) if src.endswith(name)]
        if not matches:
            return False
        positions.append(matches[0])
    return positions == sorted(positions)


def main():
    config = yaml.safe_load((ROOT / "mkdocs.yml").read_text())
    site = ROOT / config["site_dir"]
    source = ROOT / config["docs_dir"]
    base = (os.environ.get("DOCS_SITE_URL") or config["site_url"]).rstrip("/") + "/"
    base_url = urlsplit(base)
    verification = (
        os.environ.get("GOOGLE_SITE_VERIFICATION", "").strip()
        or config["extra"].get("google_site_verification", "")
    )
    expected_sources = set(pages(config["nav"]))
    actual_sources = {p.relative_to(source).as_posix() for p in source.rglob("*") if p.is_file()}
    errors = []
    if actual_sources != expected_sources:
        errors.append("Staged files differ from the explicit Markdown publication list")
    descriptions = config["extra"]["page_descriptions"]
    if set(descriptions) != expected_sources - {"README.md"}:
        errors.append("Page descriptions must cover exactly the published guides")
    descriptions_by_url = {}
    for name in expected_sources:
        path = Path(name)
        relative = path.with_suffix("")
        if path.stem in {"README", "index"}:
            relative = path.parent
        uri = relative.as_posix().strip(".").strip("/")
        description = config["site_description"] if name == "README.md" else descriptions.get(name)
        descriptions_by_url[base + (uri + "/" if uri else "")] = description
    expected_urls = set(descriptions_by_url)
    actual_urls = set()
    seen_descriptions = set()
    for file in site.rglob("*.html"):
        page = Page(file.read_text())
        relative = file.relative_to(site).as_posix()
        if relative == "404.html":
            continue
        page_url = base + relative.removesuffix("index.html")
        if page.canonical != page_url or page.noindex:
            errors.append(f"{relative}: incorrect canonical URL or blocked indexing")
        expected_verification = [verification] if page_url == base and verification else []
        if page.google_verification != expected_verification:
            errors.append(f"{relative}: incorrect Google ownership verification metadata")
        description = descriptions_by_url.get(page_url)
        if not description or not description.strip() or page.descriptions != [description]:
            errors.append(f"{relative}: expected one nonempty meta description for this page")
        elif description.strip() in seen_descriptions:
            errors.append(f"{relative}: duplicate meta description")
        else:
            seen_descriptions.add(description.strip())
        if not any(urljoin(page_url, link) == base + "sitemap.xml" for link in page.anchor_links):
            errors.append(f"{relative}: missing crawlable XML sitemap link")
        if not any(href.endswith("css/redis.css") for href in page.stylesheets):
            errors.append(f"{relative}: missing the Redis site stylesheet")
        if page.unwrapped_tables:
            errors.append(f"{relative}: {page.unwrapped_tables} content table(s) without a scroll wrapper")
        unsafe_ids = [i for i in page.heading_ids if SELECTOR_UNSAFE_ID.match(i)]
        if unsafe_ids and not loads_in_order(page.scripts, SCROLLSPY_ORDER):
            errors.append(
                f"{relative}: heading #{unsafe_ids[0]} breaks Bootstrap ScrollSpy unless "
                + " loads before ".join(SCROLLSPY_ORDER[1:])
            )
        actual_urls.add(page.canonical)
        for link in page.links:
            resolved = urlsplit(urljoin(page_url, link))
            if (resolved.scheme, resolved.netloc) != (base_url.scheme, base_url.netloc):
                continue
            if not resolved.path.startswith(base_url.path):
                # The companion docs are a separate project on the same Pages host.
                if link in page.anchor_links and link.startswith(FLIGHT_DOCS_PREFIX):
                    continue
                errors.append(f"{relative}: link outside project prefix: {link}")
                continue
            target = site / unquote(resolved.path[len(base_url.path):])
            if target.is_dir():
                target /= "index.html"
            if not target.is_file():
                errors.append(f"{relative}: missing link or asset: {link}")
    if actual_urls != expected_urls:
        errors.append(f"Published HTML differs from selected pages: {actual_urls ^ expected_urls}")
    sitemap = ET.parse(site / "sitemap.xml")
    sitemap_urls = {node.text for node in sitemap.findall(".//{*}loc")}
    if sitemap_urls != expected_urls:
        errors.append("Sitemap does not list exactly the selected public pages")
    search = json.loads((site / "search/search_index.json").read_text())
    if not search.get("docs"):
        errors.append("Empty site search index")
    for name in expected_sources:
        uri = Path(name).with_suffix("").as_posix() + "/"
        if Path(name).stem == "README":
            uri = str(Path(name).parent).strip(".")
            uri = uri + "/" if uri else ""
        if not any(doc["location"].split("#")[0] == uri for doc in search["docs"]):
            errors.append(f"Missing from search index: {name}")
    if f"Sitemap: {base}sitemap.xml" not in (site / "robots.txt").read_text():
        errors.append("robots.txt points to the wrong sitemap")
    if not (site / ".nojekyll").exists():
        errors.append("Missing .nojekyll")
    # MkDocs' own theme/search assets are expected; repository files are not.
    forbidden = {".md", ".jsonl", ".docx", ".rdb", ".pem", ".key", ".log", ".yaml", ".yml"}
    for file in site.rglob("*"):
        if file.suffix in forbidden:
            errors.append(f"Unexpected repository artifact: {file.relative_to(site)}")
    if errors:
        raise SystemExit("\n".join(errors))
    print(f"Verified {len(expected_urls)} HTML pages, local links/assets, canonicals, descriptions, sitemap, search, styling, table wrappers, and publication scope")


if __name__ == "__main__":
    main()
