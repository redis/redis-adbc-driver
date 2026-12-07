SELECT
  nation.n_name AS n_name,
  SUM(lineitem.l_extendedprice * (
    1 - lineitem.l_discount
  )) AS revenue
FROM customer AS customer, orders AS orders, lineitem AS lineitem, supplier AS supplier, nation AS nation, region AS region
WHERE
  customer.c_custkey = orders.o_custkey
  AND lineitem.l_orderkey = orders.o_orderkey
  AND lineitem.l_suppkey = supplier.s_suppkey
  AND customer.c_nationkey = supplier.s_nationkey
  AND supplier.s_nationkey = nation.n_nationkey
  AND nation.n_regionkey = region.r_regionkey
  AND region.r_name = 'ASIA'
  AND orders.o_orderdate >= CAST('1994-01-01' AS Nullable(DATE))
  AND orders.o_orderdate < CAST('1995-01-01' AS Nullable(DATE))
GROUP BY
  nation.n_name
ORDER BY
  revenue DESC;
