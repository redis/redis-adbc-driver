| Scenario | Managed ADBC | Unmanaged ADBC | Live ADBC | redis-py + hiredis |
|---|---:|---:|---:|---:|
| Point read, p50 (ms) | 2.989 | 2.872 | 2.687 | 0.200 |
| Fetch 100K rows, total (s) | 5.912 | 11.661 | 13.083 | 18.716 |
| Insert 10K rows, total (s) | 7.656 | 6.107 | 11.608 | 4.775 |
