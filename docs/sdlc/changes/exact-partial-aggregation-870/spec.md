# Specification

See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

Admitted RAM partitioned partial groups consume projected positional values
where the existing scan proof allows it, otherwise retaining the existing page
scan. Keep a bounded per-partition group map with exact big-integer sums,
explicit scales, non-NULL counts and typed MIN/MAX state. Evaluate every input
in original aggregate order; memoize only admitted pure numeric expressions
within one row. Preserve checked integer operations and exact decimal behavior.

Serialize representatives and partial states only when flushing groups into
the existing external merge format. Bound groups to 4,096 and estimated retained
state to 8 MiB plus one oversized row. Preserve the generic spill fallback for
high cardinality. Keep Flex on its existing combiner, and leave network commands,
snapshot visibility, cancellation, admission and deterministic serial error
replay unchanged. Unit checks compare encoded partials; integration comparisons
retain exact types/scales and complete values.

EC2 verification runs only SF 0.1 on three dedicated m7g.2xlarge hosts, one suite
per host. Verify active Software 4x QPF before each pass and independently after
it. Preserve pinned images, source fixtures, explicit CPU/memory limits and
all four engines. Every query has one warm-up plus three timed full fetches;
validate all outputs. Before/after uses the same loaded fixture, with baseline
and changed outputs kept separately. Report profiler perturbation separately.
