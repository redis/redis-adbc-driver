SELECT
  customer.c_name AS c_name,
  customer.c_custkey AS c_custkey,
  orders.o_orderkey AS o_orderkey,
  orders.o_orderdate AS o_orderdate,
  orders.o_totalprice AS o_totalprice,
  SUM(lineitem.l_quantity) AS _col_5
FROM customer AS customer, orders AS orders, lineitem AS lineitem
WHERE
  orders.o_orderkey IN (
    SELECT
      lineitem.l_orderkey AS l_orderkey
    FROM lineitem AS lineitem
    GROUP BY
      lineitem.l_orderkey
    HAVING
      SUM(lineitem.l_quantity) > 300
  )
  AND customer.c_custkey = orders.o_custkey
  AND orders.o_orderkey = lineitem.l_orderkey
GROUP BY
  customer.c_name,
  customer.c_custkey,
  orders.o_orderkey,
  orders.o_orderdate,
  orders.o_totalprice
ORDER BY
  o_totalprice DESC,
  o_orderdate
LIMIT 100;
