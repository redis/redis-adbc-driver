# Intent

Date: 2026-12-12. Base: `adaf2d66`. Requested by Albert Wong.

TPC-H Q22's scalar average rechecks a short phone-prefix membership list
and an exact decimal balance predicate for every candidate. Evaluate those
predicates using typed aggregate input slots and keep authoritative row
fetch, visibility, and validation on the same scan.

See [specification](spec.md) and [verification](plan.md).
