# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

Amended by [flex-readers](../flex-readers/intent.md): Flex mode's capability
probe now has its own permission check, and a user who may not run it gets
Flex mode without it.

## Contract

- **Namespace.** Both Flex probes (detection and Flex mode's capability probe)
  name their index `adbc:flex-probe:<uuid>` with key prefix
  `adbc:flex-probe:<uuid>:`. The documented driver user's `~adbc:*` covers it.
  It is outside `adbc:{meta}:`, `adbc:{retained:…}:`, the other reserved
  `adbc:` metadata prefixes and snapshot row and index names, and live tables
  already refuse `adbc:` prefixes.
- **Permission check.** Before `FT.CREATE`, detection calls one no-writes Redis
  Function with `FCALL_RO`, no keys, and the index name and prefix as
  arguments. It returns 1 only if `redis.acl_check_cmd` allows all of:
  - the exact `FT.CREATE` probe;
  - `FT.DROPINDEX` of the index;
  - `HGETALL` of the prefix: the user must be able to read the probe's
    keys.

  `redis.acl_check_cmd` runs neither command and writes nothing to the ACL
  log. It runs on the node that would receive the probe.
- **Outcomes.**
  - 1: the probe runs exactly as in #787.
  - 0: undecided. Default mode for that connection; nothing is cached; no
    other command is sent.
  - Any error, or a reply that isn't an integer: the connection fails with an
    I/O error naming the probe index. Nothing was created, and the check is
    not resent.

## Boundaries

- No change to the probe command, its decision rule or its cleanup.
- The function is listed in the generated manifest and the audited
  read-only entry points.

## Acceptance

- On Redis Open Source with Search, every `TestACL*` test passes, including
  the darwin-arm64 job's failures.
- A new focused test, `TestACLFlexDetection`, fails before the change and
  passes after it, for the driver user, the read-only user, and a driver user
  without the probe's keys.
- Detection still selects Flex mode on Search on Flex and default mode on RAM
  Software, with no probe index left.
- `gofmt -l` is empty, `go vet ./...` is clean, and
  `go run ./internal/cmd/genfunctions -check` passes.

## Risks

- `HGETALL` checks the prefix string itself, not every key under it. A key
  pattern that matches that string but not the keys under it (for example one
  ending in `:`) passes the check, and detection can then fail as before: the
  connection fails and names the index.
- Redis Software evaluates `redis.acl_check_cmd` on the shard, under the
  shard's view of the user. The Software fixtures here use full-access users,
  so restricted Software users aren't covered.
