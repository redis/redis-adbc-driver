# Client identity contract

After authentication the driver sends `CLIENT SETINFO LIB-NAME` with
`adbc-redis(arrow)` on direct Arrow sockets or `adbc-redis(go-redis)` on go-redis
sockets, including cluster nodes. It also sends `CLIENT SETINFO LIB-VER` with
the ADBC version. Unversioned builds report `development`.
The URI parameters `disable_identity` and `identity_suffix` leave the ADBC
identity unchanged.

Redis accounts that may publish metadata need `+client|setinfo`. An explicit
server refusal is harmless. A lost or malformed wire reply fails socket
initialization.

Online `doctor` reports the selected transport and submitted metadata for the
primary and each manifest connection. It reads the transport and identity from
the loaded driver. Older builds can report unavailable identity details while
still completing the connection check.

[Intent](intent.md) · [Implementation and verification](plan.md) ·
[Redis command reference](https://redis.io/docs/latest/commands/client-setinfo/)
