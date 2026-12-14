# Plan

1. Add explicit statement metadata and resolve it in the existing planner.
2. Add a small RESP3 transport using the connection configuration.
3. Dispatch SELECT and schema discovery through the bound plan.
4. Verify hash and JSON results and read-path isolation using Redis Software
   with effective 4x QPF and focused driver tests.
