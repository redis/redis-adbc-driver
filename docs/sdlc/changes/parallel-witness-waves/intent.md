# Overlap projected witness page waves

TPC-H Q4 reads its projected witnesses in six waves on one Arrow socket. The module serves blocked requests through a bounded native worker pool. Two independent sockets can overlap those waves without changing the query or its projection.
