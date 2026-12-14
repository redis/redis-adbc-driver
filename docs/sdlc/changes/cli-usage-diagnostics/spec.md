# Contract

See [intent](intent.md) and [plan](plan.md).

Semantic usage errors carry an unprinted diagnostic; flag-parser errors carry a printed marker. The entry point prints only unprinted usage errors and exits 2. Help exits 0. Unexpected positional arguments are usage errors. Reader ACL parsing uses the common parser; its domain validation still requires 1–1024 bytes.

Executable-level tests cover missing/oversized domains, extra arguments, missing/unknown commands, unknown flags, invalid flag values, help and successful ACL output. Each expected diagnostic appears once.
