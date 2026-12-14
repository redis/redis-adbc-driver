# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Remaining "stopgap" text

After the change, `git grep -i stopgap` matches only:
- dated records: change records under `docs/sdlc/changes/`, the dated
  benchmark and performance reports, and recorded check lists
  (`checks.json`) that name `TestFlexStopgap` as it ran then;
- links to the `322-flex-stopgap` change record, whose directory keeps its
  name;
- `go/pkg/driver.go`, a generated file, where the word describes a temporary
  log-file option, not Flex.

## Checks

- **Links:** a relative-link and heading-anchor check over every changed
  Markdown file and every file that links to the Flex guide or the unmanaged
  tables guide found no broken link. The same check flagged a planted missing
  file and a planted missing anchor.
- `gofmt -l` printed nothing; `go vet ./...` was clean.
- **Unit-only Go pass** (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u
  REDIS_FLEX_URI go test -count=1 -p 1 -timeout=30m ./...`): every package
  passed.
- **ClickBench helpers:** CI's command (`uv run --no-project --with pyarrow
  --with redis --with adbc-driver-manager --with 'duckdb==2.0.*' python -m
  unittest discover -s benchmarks/clickbench`), run offline from the local
  cache: 156 tests, OK, 6 skipped.
- **Software Flex test database** (the fixture in
  [flex-test-harness's validation](../flex-test-harness/validation.md#fixture)),
  `go test -count=1 -p 1 -timeout=30m -v` on `TestFlexMode`,
  `TestFlexAutoDetectOnFlex`, `TestFlexProbeNoMetadata`,
  `TestFlexRejectsUnsupportedCapabilities`, `TestSnapshotFlexContracts`,
  `TestUnmanagedLiveSourceWrites`, `TestNativeReaderHashVisibility`,
  `TestSnapshotAlterCompatibility` and `TestSnapshotTemporaryCompatibility`:
  six passed, and the last three skipped after asserting the new refusal
  (`Flex mode does not support ALTER TABLE`). `TestUnmanagedLiveSourceWrites`
  asserts the CREATE INDEX refusal text in Flex mode.

## Limitations

- No full Flex or RAM suite was run; the change is wording, names and one
  error string. Other tests assert the refusal through the same helper.
- No Redis Open Source run; no test there depends on the renamed text.
