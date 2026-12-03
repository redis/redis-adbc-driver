# Intent

2026-12-02; base `claude/flex-harness-gaps` (`ec68d0de`, #788), which is based
on #787's `8909aaf6` (merged to main as `d76ee305`). A regression in #787, found by #788's CI and fixed
under Auto-fix for #788. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

#787 made Flex detection (`adbc.redis.flex=auto`, the default) run on every
connection. Its probe creates and drops an `adbc-flex-probe:<uuid>` index. On
Redis Open Source with Search, the darwin-arm64 job's ACL tests failed on #787
and on #788:

- **Documented driver user** (`~adbc:*`, `~public:*`, with `+ft.create` and
  `+ft.dropindex`): `FT.CREATE` succeeds, but Search refuses `FT.DROPINDEX`
  (`NOPERM User does not have the required permissions to query the index`),
  because the user can't read the probe's key prefix. The connection fails and
  the probe index is left behind.
- **Documented read-only user** (no `FT.CREATE`): the refusal is logged, so
  `expectNoDenials` fails. Default mode was still chosen.

Before #787, only `adbc.redis.flex=true` probed, so these users never sent the
probe.

## Desired behavior

- The documented driver user connects, detection decides, and no probe index
  is left behind.
- A user who can't create, drop and read the probe keeps default mode for that
  connection, as any undecided detection does, and is sent nothing its ACL
  would refuse.
- Search on Flex is still detected for users who can run the probe.

## Exclusions

- The detection rule itself (one SORTABLE probe, only a direct native refusal
  decides, never resent) is unchanged.
- Read-only users on Flex still need `adbc.redis.flex=true`, whose capability
  probe writes; making Flex mode work for them is separate.
