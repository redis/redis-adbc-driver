SELECT
  customer.c_nation AS c_nation,
  supplier.s_nation AS s_nation,
  date_.d_year AS d_year,
  SUM(lineorder.lo_revenue) AS revenue
FROM customer AS customer, lineorder AS lineorder, supplier AS supplier, date_ AS date_
WHERE
  lineorder.lo_custkey = customer.c_custkey
  AND lineorder.lo_suppkey = supplier.s_suppkey
  AND lineorder.lo_orderdate = date_.d_datekey
  AND customer.c_region = 'ASIA'
  AND supplier.s_region = 'ASIA'
  AND date_.d_year >= 1992
  AND date_.d_year <= 1997
GROUP BY
  customer.c_nation,
  supplier.s_nation,
  date_.d_year
ORDER BY
  d_year ASC,
  revenue DESC;
