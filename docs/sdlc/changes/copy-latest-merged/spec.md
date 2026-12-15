# Spec

Date: 2026-12-15. User-requested benchmark rerun.

Six API paths, 10,000 rows x105 fields, API groups128/1000/10000, seven measured repeats and one warmup. Verified4xQPF, all fields indexed before timing, verifiedTLS, AOFalways versus logged/fsync/synchronous commits. EqualCPU/memory/storage budgets. Time encoding/conversion/submission through durable acknowledgment; readiness separately. Exact every-field validation. Record actual internal command counts with auto batching. Retain old dated results. Private identifiers and module source excluded. Cleanup all task resources.
