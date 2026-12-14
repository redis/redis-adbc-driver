SELECT
  customer.c_custkey AS c_custkey,
  customer.c_name AS c_name,
  SUM(lineitem.l_extendedprice * (
    1 - lineitem.l_discount
  )) AS revenue,
  customer.c_acctbal AS c_acctbal,
  nation.n_name AS n_name,
  customer.c_address AS c_address,
  customer.c_phone AS c_phone,
  customer.c_comment AS c_comment
FROM customer AS customer, orders AS orders, lineitem AS lineitem, nation AS nation
WHERE
  customer.c_custkey = orders.o_custkey
  AND lineitem.l_orderkey = orders.o_orderkey
  AND orders.o_orderdate >= CAST('1993-10-01' AS Nullable(DATE))
  AND orders.o_orderdate < CAST('1994-01-01' AS Nullable(DATE))
  AND lineitem.l_returnflag = 'R'
  AND customer.c_nationkey = nation.n_nationkey
GROUP BY
  customer.c_custkey,
  customer.c_name,
  customer.c_acctbal,
  customer.c_phone,
  nation.n_name,
  customer.c_address,
  customer.c_comment
ORDER BY
  revenue DESC
LIMIT 20;
