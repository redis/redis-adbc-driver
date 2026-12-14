# Specification

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

- **Permission check.** Before its first command, Flex mode's capability probe
  (`configureSearch`) calls one no-writes Redis Function with `FCALL_RO`, no
  keys, and as arguments the probe index, its key prefix, its one key and the
  exact `FT.CREATE` arguments. It returns 1 only if `redis.acl_check_cmd`
  allows all of the probe's commands:
  - the exact `FT.CREATE` of the plain probe index;
  - `HSET`, `HMGET` and `DEL` of the probe's key;
  - `FT.SEARCH` and `FT.DROPINDEX` of the index;
  - `HGETALL` of the prefix, as in detection's check.

  `redis.acl_check_cmd` runs none of them and writes nothing to the ACL log.
  The check is sent to the node that would receive the probe.
- **Outcomes.**
  - 1: the probe runs exactly as before.
  - 0: the connection uses Flex mode without the probe. No other probe command
    is sent.
  - Any error, or a reply that isn't an integer: the connection fails with an
    I/O error naming the probe index. Nothing was created, and the check is
    not resent.
- **Unmanaged HASH adoption** in Flex mode runs the same probe. When it is
  skipped, its in-place checklist reports a warning instead of "probe passed".
- **Refusal.** A default-mode connection refuses a plain-index table with
  `NotImplemented`: `table "<schema>"."<table>" was created in Flex mode:
  plain-index tables require adbc.redis.flex=true`. When the connection's
  `auto` detection was inconclusive, the error adds that, and that a user who
  may not create and drop the detection index must set the option.

## Boundaries

- No change to detection, its permission check or its memo.
- Skipping the probe grants nothing: every later command still meets the
  user's ACL. A connection that skips it hasn't proved the deployment's plain
  Search support; see the risks.
- The function is listed in the generated manifest and the audited read-only
  entry points.

## Acceptance

- A focused test, `TestACLFlexReadOnlyUser`, fails before the change (the
  `true` connection fails at the probe's `FT.CREATE`) and passes after it. On
  Redis Open Source it:
  - creates a table in Flex mode as the admin;
  - connects the documented read-only user with `true` (mode `true`), reads
    with `count(*)`, `ORDER BY`, `WHERE`, `ORDER BY … LIMIT` and `GROUP BY`,
    logs no ACL denial and leaves no probe index;
  - checks that an `INSERT` still gets the reader's write refusal;
  - connects the same user with `auto` (mode `false`) and checks the refusal
    text.
- `TestACLFlexCapabilityProbe` calls the probe directly on Open Source: the
  documented driver user runs it, and the read-only user and a driver user
  without the probe's keys skip it. None logs an ACL denial or leaves a probe
  index.
- Unit tests cover the skipped probe, a refused check, a transport error, a
  non-integer reply, the checked `FT.CREATE` arguments, and the refusal text
  with and without the detection hint.
- The existing ACL, Flex and full suites pass as before.
- `gofmt -l` is empty, `go vet ./...` is clean, and
  `go run ./internal/cmd/genfunctions -check` passes.

## Risks

- A user who may run some but not all of the probe's commands gets Flex mode
  without the probe. On a deployment without plain Search support, its reads
  then fail at their first refused command instead of at connect.
- As in detection, `HGETALL` checks the prefix string, not every key under it.
- Restricted users on Redis Software aren't covered: Software refuses
  `ACL SETUSER`, so the ACL tests skip there.
