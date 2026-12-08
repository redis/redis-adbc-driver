SELECT
  SUM(lo_revenue),
  d_year,
  p_brand1
FROM lineorder, date_, part, supplier
WHERE
  lo_orderdate = d_datekey
  AND lo_partkey = p_partkey
  AND lo_suppkey = s_suppkey
  AND /* OK to add p_mfgr=’MFGR#2’ */ /* OK to add p_category=’MFGR#22’ */ p_brand1 = 'MFGR#2221'
  AND s_region = 'EUROPE'
GROUP BY
  d_year,
  p_brand1
ORDER BY
  d_year,
  p_brand1;
