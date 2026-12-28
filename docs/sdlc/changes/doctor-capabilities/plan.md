# Implementation and verification

[Intent](intent.md) · [Specification](spec.md)

1. Add Redis capability discovery through a native database option and reuse
   the Arrow transport command inventory.
2. Report capabilities from online doctor and retain its independent SQL check.
3. Exercise missing, partial, denied and inconclusive discovery, and verify
   live, unmanaged and managed modes on Redis Software with verified 4x QPF.

## Verification

- The shared native library built with `make -C go build`. The Go unit suite
  passed with `REDIS_URI` unset.
- All 39 doctor tests passed on Redis Software 8.8.0, through the fixture's
  verified TLS endpoint. The fixture verified `noeviction`, active 4x QPF,
  six Search workers, `mnp` routing, and 32 connections before tests.
- The fixture had no Arrow module. The managed CLI reported missing
  `ARROW.*` commands, then passed `SELECT 1` over go-redis. A positive Arrow
  registration, partial and malformed replies, and denied discovery were
  exercised with test replies. Cluster API and Flex were outside this live run.
- Review found no outstanding actionable issues. The connection test remains
  authoritative for the exit status.
