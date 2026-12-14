# Paired SF 0.1 driver results

Sums of per-query medians (seconds); one warm-up and three fully fetched timed runs per query/engine.
All four outputs per query/engine validated in both passes. Source/query hashes and saved engine profiles match.
Baseline ran first on each host; this is one ordered pair, not a randomized statistical study.

| Suite | Baseline Redis | Changed Redis | Speedup |
|---|---:|---:|---:|
| ssb | 4.038664 | 4.081572 | 0.99x |
| tpch | 30.023714 | 30.257420 | 0.99x |

## Per-query Redis medians

| Suite | Query | Baseline | Changed | Speedup |
|---|---|---:|---:|---:|
| ssb | 1.1 | 0.341097 | 0.345985 | 0.99x |
| ssb | 1.2 | 0.032947 | 0.033299 | 0.99x |
| ssb | 1.3 | 0.012173 | 0.011359 | 1.07x |
| ssb | 2.1 | 0.298787 | 0.298510 | 1.00x |
| ssb | 2.2 | 0.220456 | 0.225578 | 0.98x |
| ssb | 2.3 | 0.036000 | 0.035513 | 1.01x |
| ssb | 3.1 | 0.670803 | 0.686324 | 0.98x |
| ssb | 3.2 | 0.079796 | 0.081283 | 0.98x |
| ssb | 3.3 | 0.028437 | 0.028817 | 0.99x |
| ssb | 3.4 | 0.014341 | 0.013844 | 1.04x |
| ssb | 4.1 | 0.809137 | 0.821371 | 0.99x |
| ssb | 4.2 | 0.663388 | 0.666806 | 0.99x |
| ssb | 4.3 | 0.831302 | 0.832882 | 1.00x |
| tpch | 1 | 3.211247 | 3.273345 | 0.98x |
| tpch | 2 | 0.427820 | 0.418490 | 1.02x |
| tpch | 3 | 2.580162 | 2.577558 | 1.00x |
| tpch | 4 | 0.587249 | 0.585771 | 1.00x |
| tpch | 5 | 2.630246 | 2.613737 | 1.01x |
| tpch | 6 | 0.145342 | 0.149425 | 0.97x |
| tpch | 7 | 0.731777 | 0.728197 | 1.00x |
| tpch | 8 | 1.182359 | 1.185532 | 1.00x |
| tpch | 9 | 4.731062 | 4.725909 | 1.00x |
| tpch | 10 | 2.293630 | 2.302164 | 1.00x |
| tpch | 11 | 0.228165 | 0.232929 | 0.98x |
| tpch | 12 | 0.839629 | 0.875128 | 0.96x |
| tpch | 13 | 2.216606 | 2.250250 | 0.99x |
| tpch | 14 | 0.304536 | 0.306268 | 0.99x |
| tpch | 15 | 0.153016 | 0.159466 | 0.96x |
| tpch | 16 | 0.762997 | 0.777029 | 0.98x |
| tpch | 17 | 0.035975 | 0.036032 | 1.00x |
| tpch | 18 | 2.652553 | 2.761770 | 0.96x |
| tpch | 19 | 0.179994 | 0.182214 | 0.99x |
| tpch | 20 | 0.153314 | 0.153341 | 1.00x |
| tpch | 21 | 2.523827 | 2.513399 | 1.00x |
| tpch | 22 | 1.452207 | 1.449467 | 1.00x |
