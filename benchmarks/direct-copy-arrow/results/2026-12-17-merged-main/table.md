Pooled median milliseconds to finish the whole batch. Lower is faster.

### Without secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 11.48 | 16.41 | 92.22 | 174.77 |
| Direct Arrow HASH | 71.59 | 19.81 | 727.66 | 196.63 |
| Native Redis MULTI/EXEC | 89.76 | 55.54 | 878.83 | 578.89 |
| Native Redis pipeline | 528.98 | 55.02 | 5,411.87 | 562.54 |
| ADBC live | 91.12 | 107.36 | 814.17 | 980.27 |
| ADBC unmanaged | 183.85 | 63.27 | 1,738.17 | 548.55 |
| ADBC managed | 255.06 | 56.47 | 2,164.20 | 252.25 |

### With all 105 secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 175.92 | 16.74 | 2,020.42 | 170.24 |
| Direct Arrow HASH | 198.51 | 19.65 | 2,028.28 | 197.05 |
| Native Redis MULTI/EXEC | 219.15 | 55.38 | 2,246.18 | 568.22 |
| Native Redis pipeline | 664.23 | 55.06 | 6,958.56 | 579.28 |
| ADBC live | 224.19 | 130.20 | 2,210.10 | 1,131.45 |
| ADBC unmanaged | 209.41 | 62.70 | 2,077.39 | 544.65 |
| ADBC managed | 415.88 | 56.75 | 3,894.64 | 262.22 |
