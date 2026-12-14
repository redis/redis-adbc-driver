/*
 * MkDocs 1.6.1 bundles Bootstrap 5.3.2. Its ScrollSpy turns each sidebar link
 * into a CSS selector, and heading IDs that start with a digit (the README's
 * "1. Build and install" becomes #1-build-and-install) are not valid selectors.
 * The constructor then throws, which stops the theme's base.js before it sets up
 * keyboard shortcuts and section highlighting. This replaces only the section
 * lookup: find each section by ID and keep Bootstrap's own map keys, which
 * its scroll observer already matches as "#" + element.id.
 * Loaded after bootstrap.bundle.min.js and before base.js; see main.html.
 *
 * Bootstrap 5.3.9 (latest 5.x, 2026-11-11) still builds the selector.
 * Bootstrap 6.0.0-alpha.2 resolves sections with getElementById, as this does;
 * remove this file once the theme ships a Bootstrap release with that lookup.
 */
(function () {
  "use strict";

  var ScrollSpy = window.bootstrap && window.bootstrap.ScrollSpy;
  if (!ScrollSpy || typeof ScrollSpy.prototype._initializeTargetsAndObservables !== "function") {
    return;
  }

  function isDisabled(link) {
    return link.classList.contains("disabled") ||
      (link.hasAttribute("disabled") && link.getAttribute("disabled") !== "false");
  }

  function isVisible(element) {
    return element.getClientRects().length > 0 &&
      window.getComputedStyle(element).getPropertyValue("visibility") === "visible";
  }

  ScrollSpy.prototype._initializeTargetsAndObservables = function () {
    this._targetLinks = new Map();
    this._observableSections = new Map();

    var links = this._config.target.querySelectorAll("[href]");
    for (var i = 0; i < links.length; i++) {
      var link = links[i];
      if (!link.hash || isDisabled(link)) {
        continue;
      }
      var hash = decodeURI(link.hash);
      var section = document.getElementById(hash.slice(1));
      if (section && this._element.contains(section) && isVisible(section)) {
        this._targetLinks.set(hash, link);
        this._observableSections.set(link.hash, section);
      }
    }
  };
})();
