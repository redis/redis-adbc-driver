# Integration contract

Date: 2026-12-13. Status: implemented; human review pending.
Source and request: [intent](intent.md). Verification: [plan](plan.md).

Keep the full-join capture branch, guarded by its matching plan and keys-only
shape, followed by main's independent item-HAVING capture branch. Each branch
retains its own schema validation and read/merge behavior. An inactive capture
must leave the next dispatch branch reachable. Preserve all other main changes.

Acceptance: the merged package compiles; compact full-join partial/NULL-mask
and item-HAVING multiplicity tests pass; the unit-only package suite and vet pass.
These checks do not establish live Arrow-module or Redis Software compatibility.
Historical Q97 timings in the PR remain measurements of their original revision.
