Pooled median milliseconds for the full batch. Lower is faster.

### Without secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 11.47 | 16.83 | 91.59 | 172.87 |
| Direct typed Arrow | 35.25 | 19.41 | 348.86 | 203.99 |
| Native Redis MULTI/EXEC | 52.57 | 54.43 | 502.24 | 552.12 |
| Native Redis pipeline | 421.94 | 53.98 | 4,781.34 | 553.99 |
| ADBC live | 48.34 | 103.47 | 429.36 | 969.63 |
| ADBC unmanaged | 143.04 | 62.42 | 1,346.16 | 553.62 |
| ADBC managed | 175.32 | 50.93 | 1,692.15 | 256.13 |

### With all 105 fields indexed

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 163.46 | 17.14 | 2,027.83 | 172.48 |
| Direct typed Arrow | 159.53 | 19.43 | 1,710.25 | 205.25 |
| Native Redis MULTI/EXEC | 172.37 | 54.45 | 1,790.81 | 541.78 |
| Native Redis pipeline | 531.56 | 53.73 | 6,262.71 | 562.09 |
| ADBC live | 180.92 | 123.27 | 1,831.21 | 1,098.04 |
| ADBC unmanaged | 169.98 | 60.59 | 1,731.46 | 551.48 |
| ADBC managed | 355.38 | 51.38 | 3,282.49 | 259.15 |
