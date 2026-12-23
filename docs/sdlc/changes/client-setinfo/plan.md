# Client identity implementation and verification

Build the identity in `go/database.go`, pipeline ADBC metadata in the native and
direct handshakes, and document the ACL behavior in the driver reference.

Exercise the exact wire commands and cover URI overrides, permission denials
and lost replies on native, cluster and direct Arrow sockets. Run the
existing writer, reader and connection naming ACL tests against Redis Software
with verified 4x QPF.

The Go unit suite passed with Redis endpoint variables unset. Wire tests passed
for native, Cluster API, direct Arrow, Arrow execution and Arrow retained-source
sockets. The targeted ACL suite passed on Redis Software 8.8.0 after verifying
active 4x QPF, six Search workers and effective routing. The rebuilt native
library passed online Python `doctor` over TLS, including both manifest checks,
and passed offline `doctor`.

For the doctor output, expose the same identity values through a read-only
connection option and compare them with the wire commands. The Go handshake
test passed. All 37 Python doctor tests passed against the rebuilt driver on
Redis Software 8.8.0 with verified 4x QPF, using go-redis.

A separate TLS run used Redis Software 8.8.0 with Arrow module 0.0.38.
The management API verified active 4x QPF, six Search workers, `mnp`
routing and 32 connections before `doctor --mode managed --check-manifests`
exited 0. Its primary connection and both manifest connections selected Arrow
and reported `LIB-NAME adbc-redis(arrow,managed)` and `LIB-VER v0.0.38`.
The source build used the tag of the latest published GitHub release.
`doctor --mode live` and `doctor --mode unmanaged` each passed on the same
fixture and reported their respective mode in `LIB-NAME`. All 37 doctor tests
passed again against the Arrow fixture.

[Intent](intent.md) · [Specification](spec.md)
