# Reuse complete projected membership in positional scans

The Dec 12, 2026 PostgreSQL comparison showed TPC-H Q22 at about 240 ms
on Redis after exact projected memberships reduced the inner search.
The driver still prepared every outer page as though it needed to probe
that inner relation. Avoid that preparation after all such probes can
use complete statement-local bitmaps.

This change builds on driver `3ee7a1eb` using the published Arrow segment
keyset command. It applies to both `EXISTS` and `NOT EXISTS` with the
existing single integer equality eligibility.

[Specification](spec.md) · [Verification plan](plan.md)
