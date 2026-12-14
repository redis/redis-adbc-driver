# Specification

A statement option binds one SQL table to a Redis index, a storage format and
typed field projections. Resolve that relation locally in the normal SQL
binder. Push only predicates and ordering whose semantics the direct execution
can preserve. The existing SQL evaluator handles scalar residuals and order
that must use exact values. Unsupported shapes return an ADBC error.

Execute ARROW.SEARCH over direct RESP3 with the connection's credentials,
TLS and timeouts. Validate the server's Arrow schema and retain projected
buffers directly. Support multiple pages with a declared unique, sortable,
non-null BIGINT key in the exact integer range of Query Engine.
