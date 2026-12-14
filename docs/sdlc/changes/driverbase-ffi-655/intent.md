# Intent

Requested 2026-12-07: work on [#655](https://github.com/redis/redis-adbc-driver/issues/655). Base: `4a641e2f` (main). Status: local change, part of the issue. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

`go/pkg/driver.go` says it is generated from driverbase-go's FFI template, but it carries local fixes. Regenerating it would drop the C-owned handle holders and bring back the `checkptr` abort recorded in #458. Nothing checked how far the file had drifted from the template.

Upstream state on 2026-12-07:
- [driverbase-go#247](https://github.com/adbc-drivers/driverbase-go/pull/247) (handle holders, for [#245](https://github.com/adbc-drivers/driverbase-go/issues/245)) and [#248](https://github.com/adbc-drivers/driverbase-go/pull/248) (tests for [#246](https://github.com/adbc-drivers/driverbase-go/issues/246)) are still open and unreviewed.
- [driverbase-go#258](https://github.com/adbc-drivers/driverbase-go/pull/258) (merged 2026-12-03) releases the imported reader in `StatementBindStream`. That is step (a) of the plan the maintainers agreed in [#243](https://github.com/adbc-drivers/driverbase-go/issues/243). It is the only template change since our pin `809dff5b62b1`. Steps (b), stopping the placeholder `Bind`/`BindStream` from releasing caller inputs, and (c), a C validation run under ASAN/UBSAN, are not started. So the forced GC calls stay.

Diffing a regenerated template against `driver.go` found one local regression and some local edits with no purpose:
- `ADBC_DRIVER_REDIS_LOG_LEVEL=warn` left the level at Error. The local file split the template's `case "warn", "warning":` into `case "warn":` and `case "warning":`, and Go switch cases do not fall through. `warning` worked; `warn`, the value the driver's own hint prints, did not.
- The local file merged `setErr` and `fmtErr` into one printf-style `setErr` called with `"%s"`. The pinned template already forwards error text literally (the corrected [#246](https://github.com/adbc-drivers/driverbase-go/issues/246) report), so this was a 60-line difference with no change in behavior.

Desired:
- `driver.go` equals the template at the go.mod pin plus a checked-in, documented patch of local additions. A check enforces this in CI, so neither regeneration nor a hand edit can silently drop or add a difference.
- Fix the `warn` regression, with a failing test first.
- Re-run the ownership and lifetime gates used for #446/#458 (strict `checkptr` and `cgocheck2`, ASAN and UBSAN native probes), for the current bridge and for the four-call GC omission candidate. This is evidence for the upstream GC removal, not a policy change.

Excluded:
- Removing `runtime.GC()`. #655 asks for that by regenerating after upstream ships steps (a) to (c).
- Moving the driverbase pin. Main also carries breaking driverbase changes (#253, #257), and #247 is not merged.
- Opening upstream PRs. They need the requestor's go-ahead.

#655 stays open.
