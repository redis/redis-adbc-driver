# Scanner cache reuse specification

See [intent](intent.md) and [plan](plan.md).

Warm both supported Linux architectures on the default branch hourly, on cache
implementation pushes, and manually. Resolve the same DuckDB wheel range as the
integration job and smoke-load the extension with that wheel. No Redis fixture is
needed. Keep PR caches isolated and do not use pull_request_target or elevated
permissions. Retain the exact scanner key and log its full toolchain input.

Compiler caches use content-based compiler identity and workspace-relative paths,
with the existing 1 GiB ceiling. Preserve ccache's source, compiler and flag checks. Save
successful compiler output before downstream integration failures. Include engine
and toolchain identity in the primary key so an unchanged main SHA can save a new
entry after an image rollout; retain broader restore prefixes for safe object reuse. Print statistics
on builds so future cold builds can distinguish lookup hits from object reuse.

A runner rollout still requires a first build for a genuinely new fingerprint.
The hourly job cannot guarantee a warm cache for every image during staged rollout.
