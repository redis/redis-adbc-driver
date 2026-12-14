# SF 0.1 on Software Flex on EC2, main `681dcd68`

Query records and metadata from one pass of each suite on 2026-12-04 (UTC), each suite on its own EC2 host. The method, deployment and findings are in [the validation record](../../../../docs/sdlc/changes/ec2-flex-suites/validation.md).

- **Data:** SF 0.1; `metadata.json` records `"scale_factor": 0.1` and the sources are named `<suite>-sf0.1.duckdb`. They are byte-identical to the [earlier local SF 0.1 set](../sf01-flex-a15b1e5c/README.md) (same checksums), and the exported SQL is identical too.
- **Driver:** a Linux ARM64 library built from main `681dcd68` (`driver_version` `v0.0.32-113-g681dcd68`), loaded with `REDIS_ADBC_LIBRARY`; SHA-256 `5fcc1319749408152d69d3c6f02cdb54a162addc58d316bea726beff87cf9111`. `driver_package` 0.1.0 is main's Python package at that commit.
- **Flex mode:** the profile leaves `adbc.redis.flex` at its default, `auto`. The harness does not record the mode a connection chose; the validation record explains why every connection must have used Flex mode.
- **Not comparable** with the local set: another host, client route, driver build and connection profile.

Files:
- `sources.sha256`: the generated SF 0.1 sources (TPC-H and TPC-DS DuckDB files, SSB `.tbl` files).
- `<suite>/metadata.json`, `<suite>/queries.jsonl`: unchanged harness output, direct Redis ADBC and native DuckDB.
- `<suite>/queries.sha256`: SHA-256 of each exported, unmodified query file. `run.py --prepare-only` regenerates the SQL.

Median of the three timed runs (warm-up; runs). Every record below validated against native DuckDB.

## SSB

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1.1 | 1 | 426 ms (511 ms; 432 ms/422 ms/426 ms) | 4 ms |
| Q1.2 | 1 | 191 ms (214 ms; 190 ms/191 ms/193 ms) | 3 ms |
| Q1.3 | 1 | 72 ms (82 ms; 72 ms/70 ms/72 ms) | 3 ms |
| Q2.1 | 280 | 318 ms (426 ms; 315 ms/321 ms/318 ms) | 6 ms |
| Q2.2 | 56 | 448 ms (462 ms; 446 ms/448 ms/449 ms) | 6 ms |
| Q2.3 | 7 | 261 ms (271 ms; 257 ms/261 ms/261 ms) | 5 ms |
| Q3.1 | 150 | 1.13 s (1.24 s; 1.13 s/1.12 s/1.13 s) | 8 ms |
| Q3.2 | 394 | 373 ms (403 ms; 373 ms/378 ms/369 ms) | 6 ms |
| Q3.3 | 0 | 54 ms (65 ms; 54 ms/55 ms/53 ms) | 4 ms |
| Q3.4 | 0 | 17 ms (24 ms; 17 ms/17 ms/17 ms) | 3 ms |
| Q4.1 | 35 | 4.04 s (4.09 s; 4.04 s/4.05 s/4.00 s) | 7 ms |
| Q4.2 | 100 | 4.29 s (4.36 s; 4.30 s/4.29 s/4.29 s) | 8 ms |
| Q4.3 | 48 | 3.16 s (3.13 s; 3.16 s/3.14 s/3.18 s) | 7 ms |

## TPC-H

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 4 | 5.95 s (9.78 s; 5.95 s/5.95 s/5.98 s) | 7 ms |
| Q2 | 44 | 1.67 s (1.71 s; 1.70 s/1.67 s/1.66 s) | 7 ms |
| Q3 | 10 | 5.72 s (6.04 s; 5.68 s/5.72 s/5.73 s) | 10 ms |
| Q4 | 5 | 6.47 s (6.58 s; 6.47 s/6.49 s/6.44 s) | 6 ms |
| Q5 | 5 | 1.88 s (2.60 s; 1.88 s/1.89 s/1.88 s) | 12 ms |
| Q6 | 1 | 536 ms (564 ms; 536 ms/537 ms/529 ms) | 3 ms |
| Q7 | 4 | 739 ms (881 ms; 740 ms/736 ms/739 ms) | 9 ms |
| Q8 | 2 | 11.39 s (11.44 s; 11.39 s/11.48 s/11.34 s) | 9 ms |
| Q9 | 175 | 3.29 s (5.88 s; 3.27 s/3.32 s/3.29 s) | 19 ms |
| Q10 | 20 | 2.30 s (2.36 s; 2.30 s/2.32 s/2.30 s) | 12 ms |
| Q11 | 2,541 | 233 ms (249 ms; 230 ms/235 ms/233 ms) | 9 ms |
| Q12 | 2 | 1.40 s (1.49 s; 1.40 s/1.44 s/1.38 s) | 7 ms |
| Q13 | 37 | 1.77 s (1.82 s; 1.76 s/1.77 s/1.81 s) | 22 ms |
| Q14 | 1 | 313 ms (360 ms; 310 ms/313 ms/317 ms) | 5 ms |
| Q15 | 1 | 413 ms (506 ms; 413 ms/411 ms/413 ms) | 5 ms |
| Q16 | 2,762 | 792 ms (810 ms; 792 ms/792 ms/788 ms) | 10 ms |
| Q17 | 1 | 127 ms (142 ms; 127 ms/127 ms/125 ms) | 7 ms |
| Q18 | 5 | 3.96 s (7.63 s; 3.99 s/3.95 s/3.96 s) | 11 ms |
| Q19 | 1 | 279 ms (296 ms; 279 ms/281 ms/278 ms) | 7 ms |
| Q20 | 9 | 1.05 s (1.09 s; 1.06 s/1.05 s/1.05 s) | 9 ms |
| Q21 | 47 | 8.15 s (8.52 s; 8.16 s/8.10 s/8.15 s) | 13 ms |
| Q22 | 7 | 1.74 s (2.43 s; 1.77 s/1.74 s/1.74 s) | 9 ms |

## TPC-DS

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 100 | 487 ms (619 ms; 487 ms/485 ms/493 ms) | 7 ms |
| Q2 | 2,513 | 3.86 s (6.21 s; 4.11 s/3.85 s/3.86 s) | 14 ms |
| Q3 | 15 | 156 ms (169 ms; 156 ms/156 ms/156 ms) | 4 ms |
| Q4 | 1 | 5.99 s (6.02 s; 5.97 s/6.03 s/5.99 s) | 22 ms |
| Q5 | 100 | 627 ms (681 ms; 627 ms/633 ms/627 ms) | 12 ms |
| Q6 | 12 | 425 ms (489 ms; 415 ms/429 ms/425 ms) | 10 ms |
| Q7 | 100 | 614 ms (642 ms; 614 ms/611 ms/621 ms) | 11 ms |
| Q8 | 0 | 172 ms (194 ms; 172 ms/169 ms/175 ms) | 9 ms |
| Q9 | 1 | 3.92 s (3.92 s; 3.92 s/3.92 s/3.91 s) | 13 ms |
| Q10 | 2 | 863 ms (910 ms; 870 ms/863 ms/858 ms) | 16 ms |
| Q11 | 6 | 3.79 s (3.86 s; 3.77 s/3.79 s/3.80 s) | 15 ms |
| Q12 | 100 | 404 ms (418 ms; 406 ms/403 ms/404 ms) | 6 ms |
| Q13 | 1 | 1.01 s (1.17 s; 1.01 s/1.01 s/990 ms) | 14 ms |
| Q14 | 100 | 7.93 s (8.02 s; 7.93 s/7.96 s/7.88 s) | 29 ms |
| Q15 | 33 | 2.32 s (2.33 s; 2.32 s/2.31 s/2.32 s) | 5 ms |
| Q16 | 1 | 1.46 s (1.47 s; 1.45 s/1.46 s/1.46 s) | 10 ms |
| Q17 | 1 | 853 ms (863 ms; 853 ms/853 ms/842 ms) | 14 ms |
| Q18 | 100 | 588 ms (659 ms; 588 ms/585 ms/589 ms) | 18 ms |
| Q19 | 10 | 1.35 s (1.35 s; 1.35 s/1.35 s/1.35 s) | 7 ms |
| Q20 | 100 | 186 ms (199 ms; 191 ms/185 ms/186 ms) | 6 ms |
| Q21 | 32 | 86 ms (95 ms; 86 ms/86 ms/86 ms) | 4 ms |
| Q22 | 100 | 863 ms (902 ms; 875 ms/863 ms/861 ms) | 7 ms |
| Q23 | 1 | 6.67 s (6.70 s; 6.70 s/6.63 s/6.67 s) | 24 ms |
| Q24 | 0 | 1.01 s (1.02 s; 1.02 s/1.01 s/1.01 s) | 6 ms |
| Q25 | 0 | 656 ms (668 ms; 650 ms/669 ms/656 ms) | 12 ms |
| Q26 | 100 | 1.71 s (1.73 s; 1.71 s/1.71 s/1.70 s) | 9 ms |
| Q27 | 100 | 706 ms (732 ms; 709 ms/706 ms/704 ms) | 13 ms |
| Q28 | 1 | 918 ms (940 ms; 918 ms/905 ms/923 ms) | 15 ms |
| Q29 | 1 | 832 ms (849 ms; 832 ms/828 ms/837 ms) | 12 ms |
| Q30 | 21 | 346 ms (365 ms; 346 ms/347 ms/346 ms) | 10 ms |
| Q31 | 3 | 639 ms (654 ms; 632 ms/639 ms/641 ms) | 14 ms |
| Q32 | 1 | 22 ms (29 ms; 22 ms/22 ms/21 ms) | 4 ms |
| Q33 | 100 | 3.89 s (3.92 s; 3.89 s/3.89 s/3.91 s) | 9 ms |
| Q34 | 51 | 282 ms (311 ms; 282 ms/282 ms/285 ms) | 8 ms |
| Q35 | 100 | 2.50 s (2.92 s; 2.48 s/2.51 s/2.50 s) | 14 ms |
| Q36 | 100 | 753 ms (773 ms; 745 ms/753 ms/762 ms) | 14 ms |
| Q37 | 0 | 22 ms (30 ms; 22 ms/23 ms/22 ms) | 4 ms |
| Q38 | 1 | 1.78 s (1.82 s; 1.78 s/1.79 s/1.78 s) | 9 ms |
| Q39 | 5 | 175 ms (206 ms; 174 ms/175 ms/183 ms) | 6 ms |
| Q40 | 44 | 217 ms (459 ms; 217 ms/221 ms/216 ms) | 6 ms |
| Q41 | 0 | 161 ms (167 ms; 158 ms/163 ms/161 ms) | 9 ms |
| Q42 | 4 | 78 ms (86 ms; 78 ms/78 ms/77 ms) | 4 ms |
| Q43 | 1 | 708 ms (735 ms; 711 ms/700 ms/708 ms) | 7 ms |
| Q44 | 0 | 22 ms (29 ms; 22 ms/22 ms/22 ms) | 4 ms |
| Q45 | 24 | 1.46 s (1.48 s; 1.46 s/1.46 s/1.46 s) | 7 ms |
| Q46 | 100 | 1.56 s (1.58 s; 1.57 s/1.55 s/1.56 s) | 11 ms |
| Q47 | 100 | 1.13 s (1.14 s; 1.12 s/1.13 s/1.14 s) | 19 ms |
| Q48 | 1 | 1.08 s (1.11 s; 1.08 s/1.06 s/1.09 s) | 12 ms |
| Q49 | 6 | 417 ms (416 ms; 417 ms/417 ms/405 ms) | 12 ms |
| Q50 | 1 | 1.15 s (1.19 s; 1.14 s/1.15 s/1.16 s) | 9 ms |
| Q51 | 100 | 2.97 s (2.98 s; 2.97 s/2.95 s/2.97 s) | 31 ms |
| Q52 | 11 | 76 ms (84 ms; 76 ms/76 ms/77 ms) | 4 ms |
| Q53 | 100 | 144 ms (156 ms; 146 ms/144 ms/144 ms) | 8 ms |
| Q54 | 0 | 805 ms (825 ms; 804 ms/813 ms/805 ms) | 9 ms |
| Q55 | 20 | 96 ms (102 ms; 96 ms/96 ms/93 ms) | 4 ms |
| Q56 | 37 | 2.53 s (2.55 s; 2.53 s/2.52 s/2.53 s) | 9 ms |
| Q57 | 100 | 683 ms (706 ms; 678 ms/688 ms/683 ms) | 16 ms |
| Q58 | 0 | 4.34 s (4.37 s; 4.34 s/4.35 s/4.33 s) | 9 ms |
| Q59 | 100 | 2.35 s (2.43 s; 2.34 s/2.35 s/2.35 s) | 15 ms |
| Q60 | 100 | 3.15 s (3.17 s; 3.16 s/3.14 s/3.15 s) | 10 ms |
| Q61 | 1 | 6.27 s (6.29 s; 6.26 s/6.27 s/6.27 s) | 10 ms |
| Q62 | 6 | 347 ms (384 ms; 345 ms/351 ms/347 ms) | 7 ms |
| Q63 | 100 | 146 ms (156 ms; 145 ms/150 ms/146 ms) | 9 ms |
| Q64 | 0 | 5.15 s (5.20 s; 5.17 s/5.15 s/5.13 s) | 20 ms |
| Q65 | 0 | 1.39 s (1.42 s; 1.39 s/1.39 s/1.39 s) | 7 ms |
| Q66 | 1 | 846 ms (895 ms; 844 ms/846 ms/855 ms) | 25 ms |
| Q67 | 100 | 2.46 s (2.48 s; 2.48 s/2.45 s/2.46 s) | 25 ms |
| Q68 | 100 | 1.09 s (1.11 s; 1.09 s/1.09 s/1.09 s) | 10 ms |
| Q69 | 72 | 897 ms (922 ms; 893 ms/897 ms/900 ms) | 11 ms |
| Q70 | 3 | 1.56 s (1.62 s; 1.56 s/1.57 s/1.56 s) | 9 ms |
| Q71 | 58 | 819 ms (836 ms; 820 ms/819 ms/809 ms) | 7 ms |
| Q72 | 49 | 2.22 s (2.25 s; 2.20 s/2.22 s/2.24 s) | 27 ms |
| Q73 | 1 | 188 ms (203 ms; 188 ms/190 ms/187 ms) | 7 ms |
| Q74 | 7 | 2.01 s (2.03 s; 2.01 s/1.99 s/2.01 s) | 14 ms |
| Q75 | 23 | 3.22 s (3.29 s; 3.22 s/3.18 s/3.24 s) | 14 ms |
| Q76 | 100 | 6.85 s (6.84 s; 6.81 s/6.86 s/6.85 s) | 8 ms |
| Q77 | 10 | 1.27 s (1.29 s; 1.27 s/1.28 s/1.27 s) | 11 ms |
| Q78 | 100 | 2.57 s (2.59 s; 2.58 s/2.56 s/2.57 s) | 20 ms |
| Q79 | 100 | 564 ms (597 ms; 562 ms/576 ms/564 ms) | 9 ms |
| Q80 | 100 | 1.37 s (1.63 s; 1.38 s/1.37 s/1.37 s) | 14 ms |
| Q81 | 34 | 494 ms (505 ms; 496 ms/494 ms/492 ms) | 11 ms |
| Q82 | 0 | 24 ms (30 ms; 23 ms/24 ms/24 ms) | 3 ms |
| Q83 | 6 | 5.26 s (5.30 s; 5.26 s/5.26 s/5.28 s) | 9 ms |
| Q84 | 4 | 585 ms (593 ms; 576 ms/585 ms/593 ms) | 7 ms |
| Q85 | 0 | 1.67 s (1.68 s; 1.67 s/1.67 s/1.67 s) | 12 ms |
| Q86 | 100 | 274 ms (292 ms; 274 ms/272 ms/275 ms) | 7 ms |
| Q87 | 1 | 1.78 s (1.80 s; 1.80 s/1.78 s/1.77 s) | 9 ms |
| Q88 | 1 | 860 ms (873 ms; 866 ms/860 ms/855 ms) | 25 ms |
| Q89 | 100 | 211 ms (221 ms; 206 ms/214 ms/211 ms) | 8 ms |
| Q90 | 1 | 234 ms (261 ms; 234 ms/232 ms/235 ms) | 4 ms |
| Q91 | 0 | 1.73 s (1.75 s; 1.74 s/1.73 s/1.73 s) | 7 ms |
| Q92 | 1 | 30 ms (38 ms; 32 ms/30 ms/30 ms) | 5 ms |
| Q93 | 0 | 97 ms (104 ms; 97 ms/97 ms/97 ms) | 2 ms |
| Q94 | 1 | 30 ms (38 ms; 30 ms/30 ms/31 ms) | 8 ms |
| Q95 | 1 | 1.04 s (1.06 s; 1.04 s/1.03 s/1.07 s) | 7 ms |
| Q96 | 1 | 60 ms (68 ms; 60 ms/60 ms/59 ms) | 4 ms |
| Q97 | 1 | 1.55 s (1.59 s; 1.55 s/1.56 s/1.54 s) | 8 ms |
| Q98 | 250 | 260 ms (271 ms; 261 ms/260 ms/260 ms) | 7 ms |
| Q99 | 6 | 623 ms (659 ms; 623 ms/623 ms/606 ms) | 8 ms |

