# Implementation and verification

1. Add `+command|info` to the writer and `check` profiles in the
   [driver reference](../../../driver-reference.md#acl-users) and their test
   fixtures. Give read-only fixtures the generated policy's topology grants.
2. Make the atomic point-read tests expect zero atomic requests on Cluster API
   connections.

## Verification results

All runs used disposable Redis Open Source 8.8.4 containers with Search and
TLS on a macOS arm64 client through Docker published ports. They are not
Redis Software or QPF evidence.

- Single endpoint: without the change, `TestACLDriverUser` and
  `TestACLFlexReadOnlyUser` reproduced the CI `command|info` denials. With
  it, all 22 ACL and permission tests (`TestACL*` plus three reader-permission tests) passed with no skips.
- One-node cluster owning every slot (the driver selects its Cluster API
  client): without the change, both atomic point-read tests reproduced the
  nightly failures at the same assertions. With it, both passed, and the 22
  ACL tests passed. On the single endpoint, both point-read tests still
  passed through the atomic path.
- `gofmt -l` and `go vet .` reported nothing. The unit-only focused tests,
  including `TestACLReadme` and Arrow module discovery, passed.

Not run locally: the Redis Software proxy, Flex and Software Cluster API
fixtures. They need the pull-request Test and Flex runs, plus a manually
dispatched Test run for the Cluster API shards.

[Intent](intent.md) · [Specification](spec.md)
