SELECT
  SUM(lineorder.lo_revenue) AS _col_0,
  date_.d_year AS d_year,
  part.p_brand1 AS p_brand1
FROM lineorder AS lineorder, date_ AS date_, part AS part, supplier AS supplier
WHERE
  lineorder.lo_orderdate = date_.d_datekey
  AND lineorder.lo_partkey = part.p_partkey
  AND lineorder.lo_suppkey = supplier.s_suppkey
  AND part.p_category = 'MFGR#12' /* OK to add p_mfgr = ’MFGR#1’ */
  AND supplier.s_region = 'AMERICA'
GROUP BY
  date_.d_year,
  part.p_brand1
ORDER BY
  d_year,
  p_brand1;
