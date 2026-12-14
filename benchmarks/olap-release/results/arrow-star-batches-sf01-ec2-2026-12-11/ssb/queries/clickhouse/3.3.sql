SELECT
  customer.c_city AS c_city,
  supplier.s_city AS s_city,
  date_.d_year AS d_year,
  SUM(lineorder.lo_revenue) AS revenue
FROM customer AS customer, lineorder AS lineorder, supplier AS supplier, date_ AS date_
WHERE
  lineorder.lo_custkey = customer.c_custkey
  AND lineorder.lo_suppkey = supplier.s_suppkey
  AND lineorder.lo_orderdate = date_.d_datekey
  AND customer.c_nation = 'UNITED KINGDOM'
  AND (
    customer.c_city = 'UNITED KI1' OR customer.c_city = 'UNITED KI5'
  )
  AND (
    supplier.s_city = 'UNITED KI1' OR supplier.s_city = 'UNITED KI5'
  )
  AND supplier.s_nation = 'UNITED KINGDOM'
  AND date_.d_year >= 1992
  AND date_.d_year <= 1997
GROUP BY
  customer.c_city,
  supplier.s_city,
  date_.d_year
ORDER BY
  d_year ASC,
  revenue DESC;
