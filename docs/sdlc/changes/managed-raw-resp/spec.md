# Specification

Date: 2026-12-07. Status: implemented; evidence pending. See [intent](intent.md)
and [plan](plan.md). Baseline: resolved PR #879 merge commit
`7a076de4420de359162c645771e6be5b275feed6`.

Select raw transport before execution for aggregate requests with an immutable
managed descriptor and identity list aliases. Existing Flex, unmanaged, live and
nonidentity alias paths retain their selection rules. No consumed command may be
replayed through the generic decoder. Preserve same-node cursor reads, recovered
cursor cleanup, bounded cancellation cleanup and fail-closed snapshot warnings.

RESP2 array-family and RESP3 map-family reply shapes must match existing row
conversion: exact text and integers, scalar formatting, omitted unsupported or
NULL fields, list cardinality and duplicate-field behavior. Copy returned strings
from the owned frame. Bound parsing depth, reject malformed/trailing frames and
ignore legal RESP3 attributes without losing the attributed value.

Compare baseline and changed revisions using identical frozen SQL, data, runtime
harness, server settings and resource limits on the same hosts. Keep optional
HASH batch reads disabled. Require full Arrow consumption and independent result
validation for all four engines on every query before reporting performance.
Record source pins, active QPF readbacks, RAM settings and all validation limits.
Keep infrastructure identifiers, credentials, license files and raw operational
artifacts private.
