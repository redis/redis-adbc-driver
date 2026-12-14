SELECT
  date_.d_year AS d_year,
  customer.c_nation AS c_nation,
  SUM(lineorder.lo_revenue - lineorder.lo_supplycost) AS profit1
FROM date_ AS date_, customer AS customer, supplier AS supplier, part AS part, lineorder AS lineorder
WHERE
  lineorder.lo_custkey = customer.c_custkey
  AND lineorder.lo_suppkey = supplier.s_suppkey
  AND lineorder.lo_partkey = part.p_partkey
  AND lineorder.lo_orderdate = date_.d_datekey
  AND customer.c_region = 'AMERICA'
  AND supplier.s_region = 'AMERICA'
  AND (
    part.p_mfgr = 'MFGR#1' OR part.p_mfgr = 'MFGR#2'
  )
GROUP BY
  date_.d_year,
  customer.c_nation
ORDER BY
  d_year,
  c_nation;
