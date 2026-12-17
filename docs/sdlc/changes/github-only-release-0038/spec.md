# Release workflow behavior

The PyPI resolver must skip v0.0.38 for automatic and manual publication, including description revisions. Other tags continue through the existing validation.

The Linux package smoke check explicitly selects the managed HASH tools' `public` schema so the same exact output and source-preservation checks work across tags with different defaults.

[Intent](intent.md) · [Plan and verification](plan.md)
