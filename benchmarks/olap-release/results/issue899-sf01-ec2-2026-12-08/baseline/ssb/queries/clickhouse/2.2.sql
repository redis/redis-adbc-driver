SELECT
  SUM(lineorder.lo_revenue) AS _col_0,
  date_.d_year AS d_year,
  part.p_brand1 AS p_brand1
FROM lineorder AS lineorder, date_ AS date_, part AS part, supplier AS supplier
WHERE
  lineorder.lo_orderdate = date_.d_datekey
  AND lineorder.lo_partkey = part.p_partkey
  AND lineorder.lo_suppkey = supplier.s_suppkey
  AND /* OK to add p_mfgr=’MFGR#2’ */ /* OK to add p_category=’MFGR#22’ */ part.p_brand1 BETWEEN 'MFGR#2221' AND 'MFGR#2228'
  AND supplier.s_region = 'ASIA'
GROUP BY
  date_.d_year,
  part.p_brand1
ORDER BY
  d_year,
  p_brand1;
