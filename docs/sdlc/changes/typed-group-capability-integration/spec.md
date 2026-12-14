# Integration contract

Date: 2026-12-14. Status: implemented; human review pending.
Source and request: [intent](intent.md). Verification: [plan](plan.md).

Preserve every command in main's optional COMMAND INFO probe and append V15
as reply 34 (index 33). Keep prefix keys at index 31 and mixed-WHERE prefix at
index 32. V15 continues to require native V2 execution support. Retain all
name-based hook cases and both branches' capability regressions.

Acceptance: independently toggle prefix keys, mixed-WHERE prefix, V15 and V2
availability for every truncated optional reply length from zero through 34.
Each capability must depend only on its own reply and existing prerequisites.
The compact typed partial/schema/preflight tests, full unit-only suite and vet
must pass. These checks do not establish live module compatibility or timing.
