# Dependency refresh, December 2026

Date: 2026-12-09. Base: `67ed66cf`. Requestor: repository user. Author: Claude.
Status: implemented and partly verified locally; hosted CI and maintainer review pending.
See [specification](spec.md) and [plan and evidence](plan.md).

## Problem and outcome

After the [requests CVE-2026-25645 fix](../cve-2026-25645/intent.md), the user
asked which other dependencies could move to their latest releases. The
priority is Go 1.27.5 (released 2026-12-08), which includes security fixes to
`encoding/json`, `encoding/json/v2`, `mime`, `mime/multipart` and `net/http`.
The driver currently requires Go 1.27.4.

Move the toolchain and the patch- or minor-level updates whose impact the
existing checks can show. Leave out updates that need an API migration, a new
integration run, or that would change recorded benchmark environments.

## Exclusions

- driverbase-go/testutil: upstream's 11 newer commits include two breaking
  changes (`GetTablesForDBSchema` gains a `tableTypes` parameter; sqlwrapper
  query cancellation) and a change to the FFI template's BindStream reader
  release. Those touch the C boundary's ownership rules and need their own change.
- Major-version GitHub Action updates (setup-python v7, cache v6,
  setup-terraform v4, github-script v9 and the Pages actions).
- Mage 0.9.80 and the Kestra 2.0.0 SDK: their guides were validated at those
  versions, and the Kestra SDK pairs with the pinned Kestra 2.0.7 server.
- The Redis Open Source compose image (8.6.2): PR CI does not run it, and
  [compatibility](../../../compatibility.md) records 8.6.2 as the tested version.
- Benchmark harness pins and dated benchmark environments: they reproduce
  recorded runs. Broad lower bounds that already admit current releases.
