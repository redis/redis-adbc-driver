# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

Changes are limited to the test harness, fixture setup, the opt-in gate
scripts, and two corrections to ACL recipes in the documentation. Nothing
changes in driver code, SQL, options, storage or the Redis Functions
inventory.

## ACL harness on Redis Software

`aclHarness.user` still sends `ACL SETUSER … reset on >password
resetchannels <rules>` first. If the server answers `command 'acl|setuser' is
not allowed`, the harness switches to the management API for the rest of the
test. Without `REDIS_SOFTWARE_API` and `REDIS_SOFTWARE_CONTAINER` it fails
instead of skipping.

- **Users.** For each user the harness creates a role (`management: none`), a
  Redis ACL with `resetchannels` and the test's rules, a binding of that pair
  on the database, and a user with the test password. It removes all four in
  cleanup. Names get a random suffix. The user authenticates with its email;
  shards enforce and log it as `user:<uid>`.
- **Readiness.** Before returning, the harness waits until the proxy accepts
  the password and every primary knows `user:<uid>`. It then resets every
  primary's ACL LOG. Only `WRONGPASS` and "not found" count as "not yet"; any
  other error fails the test.
- **Denials.** `denials` reads `ACL LOG` on every primary with `shard-cli`
  inside the fixture container, keeps the user's entries, and returns
  `reason object`, as on Open Source.
- **Rule changes on a live user.** `setRules` replaces the four former
  mid-test `ACL SETUSER <user> ±cmd` calls. On Software it updates the ACL and
  then polls `ACL DRYRUN user:<uid> <cmd>` on every primary until each one
  applies the rule. Only `+cmd` and `-cmd` rules are accepted, so the wait is
  exact.
- **Redefining a name** creates a new principal. Connections opened before
  keep the old rules. The two tests that redefine a user connect only
  afterwards.
- **Differences recorded in tests.** The proxy answers `CLIENT SETNAME` itself
  with `NOPERM this user has no permissions to run the 'client|setname'
  command or its sub-commands`, without the user name. `TestACLClientName`
  expects that exact text on Software. Proxy refusals don't reach shard ACL
  LOGs.
- `TestRetainedPartitionIndependentACL` takes its AUTH name from
  `aclHarness.username`.

## Fixture setup

`software-setup.sh` installs the locally trusted certificate for the
management API as well as the proxy, and waits until the API verifies with
it. A reused fixture is updated only if either certificate differs. It also
writes `REDIS_SOFTWARE_API` (`https://localhost:<api port>`) and
`REDIS_SOFTWARE_CONTAINER` to `build/test.env` and `GITHUB_ENV`.
`TestSQLRBACSelect` uses `REDIS_SOFTWARE_API` when `REDIS_RBAC_TEST_API` is
unset, with `SOFTWARE_ADMIN_USER` and `SOFTWARE_ADMIN_PASSWORD` as credential
fallbacks.

## Stale opt-in tests

No CI job runs these, and both still expected behavior from before snapshots
were mandatory:

- `TestRetainedPartitionAPIControlPolicyAdmission` switched the policy to
  `allkeys-lru` before opening its publisher. Snapshot catalogs now refuse to
  open there, so the test failed before reaching its assertion. It now opens
  the publisher first. It then requires two refusals: a new connection, with
  `snapshot catalogs require maxmemory-policy noeviction`; and the publisher's
  retained execution, with InvalidState and no partitions.
- `TestTimeoutServerPaused` expected the first command after a pause to be
  the metadata read (standalone) or `FT.AGGREGATE` (cluster). Every statement
  now starts by acquiring its snapshot. On a cluster, the paused non-catalog
  primary is first reached when the statement validates its published index.
  The timeout behavior and the exact message format are unchanged.

## Other test fixes

- `TestRedisReadOnlyFunctionsOverMaxmemory` lowers a Software database's
  `memory_size` and restores it in cleanup. Software applies the size to the
  shards some time after the database reports active. Both the lowering and
  the restore now also wait until every primary shard reports a matching
  `maxmemory` in `GET /v1/shards?extra_info_keys=maxmemory`. Before, the tests
  that followed could run against the lowered limit.
- `TestAdoptIndexFailure` checked after one reaper step that its failed
  private index was gone. A step reclaims at most one zero-reference prefix,
  oldest first, so older dropped tables from earlier tests could still be
  queued ahead. PR CI hit this on amd64. The test now repeats steps until the
  index is gone, for at most 30 seconds. It still fails if the index is never
  reclaimed.
- `scripts/snapshot_reader_acl_model.py` used a model prefix without the
  protocol version. The Go model requires the prefix to start with
  `snapshotPrefix` (`adbc:{meta}:snapshot:17:`), so all six cases skipped while
  the script printed success. The prefix now includes the version. The script
  also fails unless every top-level model test passes and none skips.
- `scripts/snapshot_acl_scope.py` granted `%R~adbc:*` and `%R~public:*`, which
  matched the protocol-12 layout. Row keys now begin with the table access ID:
  `<access-id>~<escaped-schema>:{meta}:snapshot:17:rows:<generation>:<row>`. As a
  result, the public-row positive control was refused.
  - The gate now creates one principal for each documented grant: one table
    (`%R~<access-id>~*`) or the whole public schema
    (`%R~*~public:{meta}:snapshot:17:rows:*`). Each also gets the exact catalog
    grant.
  - Each principal must read the catalog and the public table. All six other
    schema checks must still be refused.
  - The gate fails if the physical prefixes stop matching this layout.
- `docs/driver-reference.md` and `docs/sql-rbac.md` still gave
  `snapshot:16:` and `adbc_snapshot16_` in their ACL recipes. They now match
  protocol 17 (`go/snapshot.go`, `go/rbac.go`).

## Risks

- CI's Software shards now run the ACL and RBAC tests. Each user costs a
  database update, so those tests take seconds longer each.
- The ACL LOG check covers shard-enforced commands only, not refusals the
  proxy gives itself.
