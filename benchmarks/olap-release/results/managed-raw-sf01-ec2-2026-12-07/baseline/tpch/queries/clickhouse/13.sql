SELECT
  c_orders.c_count AS c_count,
  COUNT(*) AS custdist
FROM (
  SELECT
    customer.c_custkey AS c_custkey,
    COUNT(orders.o_orderkey) AS c_count
  FROM customer AS customer
  LEFT OUTER JOIN orders AS orders
    ON customer.c_custkey = orders.o_custkey
    AND orders.o_comment NOT LIKE '%special%requests%'
  GROUP BY
    customer.c_custkey
) AS c_orders
GROUP BY
  c_orders.c_count
ORDER BY
  custdist DESC,
  c_count DESC;
