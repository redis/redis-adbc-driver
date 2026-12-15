# Implementation and verification

Date: 2026-12-14. Status: implementation.
[Intent](intent.md) · [Contract](spec.md)

1. Extend shared native aggregate state with bounded lazily allocated exact sets,
   weighted insertion, exact parallel union and canonical binary partials.
2. Register/package an independently discoverable capability without changing
   older command-position meaning; retain old-module fallback.
3. Bind only eligible direct typed inputs and validate/union every partial.
4. Test empty/NULL input, signed/decimal/date values, duplicate rows, overlapping
   pages/partials, weighted matches, real union capacity, malformed receipts,
   sortedness/count mismatch, cancellation and fallback. Ordinary reductions
   must retain their previous output and state layout.
5. Run Rust/package checks, full sequential Go unit tests, vet and formatting.
6. Use dedicated verified Redis Software/4x-QPF EC2 hosts for unchanged full
   TPC-DS/TPC-H/SSB and independently checked same-binary controls. Retain all
   no-op paths, regressions, exact source/binary/config identities and cleanup.

No performance or original-query activation claim is established yet.

Local pre-freeze checks: native exact implementation passed 123 Rust tests
(seven ignored) and package manifest tests. Full sequential Go unit tests passed
(root package 49.502 seconds and every subpackage); vet, formatting and diff
checks passed. The first full Go pass caught an old capability test's hard-coded
36-command length; the updated test asserts all existing positions unchanged,
V17 at index 35 and the new independent capability at index 36.
