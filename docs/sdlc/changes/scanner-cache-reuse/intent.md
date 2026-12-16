# Scanner cache reuse intent

2026-12-16; requested by the user; implementation pending CI validation.

Avoid repeated ten-minute scanner builds across unrelated PRs while retaining exact
DuckDB, architecture, source/recipe and compiler/linker binary-cache checks.
See [spec](spec.md), [plan and evidence](plan.md).
