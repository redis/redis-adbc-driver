# Validation

Date: 2026-12-15. Automated documentation review; no human approval inferred.

The README now exposes all five paths for every requested workload. The archived
batched append/COPY tests remain bulk ingestion; individual OLTP inserts are
explicitly not measured. All prior numerical table rows are preserved, including
the newly pulled managed typed-segment exports. Existing study caveats remain.
Local README links and diff whitespace were checked. No new benchmark results
are claimed by this documentation change.


## Readability follow-up

Rewrote each workload to present the observed result before its methodology.
Ordered bulk ingestion as matched COPY/Redis comparison, newer batching results,
and the historical five-path comparison. Kept all table-mode results visible;
moved configuration, source diagnostics and older export campaigns into optional
details. Preserved every table row, source link, numerical result and prior
workload anchor. Checked local README links, anchors, balanced details blocks,
unchanged content outside performance, and diff whitespace. Documentation only;
no benchmark or code tests were rerun for this editorial update.


## Supplementary report extraction

Moved wide exports, earlier export campaigns and Arrow operator diagnostics to
`benchmarks/supplementary-measurements.md`. The README retains a short link and
compatibility anchors. Rebased relative evidence links for the new location;
preserved all numerical table rows across both files. Verified local file links,
anchors, balanced details blocks and diff whitespace. Documentation only.

Arrow query optimizations were subsequently split into their own report,
`benchmarks/arrow-query-optimizations.md`, with a direct README link. The
supplementary report now contains wide-export measurements only.

Moved the larger Arrow batch study into `benchmarks/larger-arrow-batches.md`,
retaining a short README link and its existing anchor. Checked table preservation
across both files, relative links, details blocks and diff whitespace. No new
measurements or code changes.


## OLAP and bulk-ingestion scope

Moved both OLTP sections and their coverage rows to `benchmarks/oltp.md` with a
README link and compatibility anchors. Updated AGENTS.md to focus README
comparisons on OLAP SSB/TPC-DS/TPC-H and bulk ingestion. Preserved existing
point-read values, unmeasured insert status and actual Software/QPF/environment
labels. Checked table preservation across files, local links/anchors, scope and
whitespace. Documentation only; no new timings.


## Historical ingestion extraction

Moved the December 8 table-mode ingestion comparison to
`benchmarks/historical-ingestion.md`, leaving a README link and compatibility
anchor. Preserved every timing row, actual persistence settings, methodology and
source link. Checked numerical table preservation across files, local file links
and anchors, unchanged content outside the extraction and diff whitespace.
Documentation only; no new measurements.
