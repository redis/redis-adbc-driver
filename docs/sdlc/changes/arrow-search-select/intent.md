# Intent

2026-12-10. Upstream base revision 349e09ed. Requested by the user. Implementation under review.

Let ADBC SQL clients select rows from existing hash or JSON Query Engine indexes
and receive the module's Arrow batches. These statements should use the driver's
SQL planner and direct RESP3 for the read. Indexes and documents belong to the
application.
