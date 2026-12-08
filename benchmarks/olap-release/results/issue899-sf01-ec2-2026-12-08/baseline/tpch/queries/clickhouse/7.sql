SELECT
  shipping.supp_nation AS supp_nation,
  shipping.cust_nation AS cust_nation,
  shipping.l_year AS l_year,
  SUM(shipping.volume) AS revenue
FROM (
  SELECT
    n1.n_name AS supp_nation,
    n2.n_name AS cust_nation,
    EXTRACT(YEAR FROM lineitem.l_shipdate) AS l_year,
    lineitem.l_extendedprice * (
      1 - lineitem.l_discount
    ) AS volume
  FROM supplier AS supplier, lineitem AS lineitem, orders AS orders, customer AS customer, nation AS n1, nation AS n2
  WHERE
    supplier.s_suppkey = lineitem.l_suppkey
    AND orders.o_orderkey = lineitem.l_orderkey
    AND customer.c_custkey = orders.o_custkey
    AND supplier.s_nationkey = n1.n_nationkey
    AND customer.c_nationkey = n2.n_nationkey
    AND (
      (
        n1.n_name = 'FRANCE' AND n2.n_name = 'GERMANY'
      )
      OR (
        n1.n_name = 'GERMANY' AND n2.n_name = 'FRANCE'
      )
    )
    AND lineitem.l_shipdate BETWEEN CAST('1995-01-01' AS Nullable(DATE)) AND CAST('1996-12-31' AS Nullable(DATE))
) AS shipping
GROUP BY
  shipping.supp_nation,
  shipping.cust_nation,
  shipping.l_year
ORDER BY
  supp_nation,
  cust_nation,
  l_year;
