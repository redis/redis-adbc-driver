SELECT
  all_nations.o_year AS o_year,
  CAST(SUM(CASE WHEN all_nations.nation = 'BRAZIL' THEN all_nations.volume ELSE 0 END) AS Nullable(Float64)) / SUM(all_nations.volume) AS mkt_share
FROM (
  SELECT
    EXTRACT(YEAR FROM orders.o_orderdate) AS o_year,
    lineitem.l_extendedprice * (
      1 - lineitem.l_discount
    ) AS volume,
    n2.n_name AS nation
  FROM part AS part, supplier AS supplier, lineitem AS lineitem, orders AS orders, customer AS customer, nation AS n1, nation AS n2, region AS region
  WHERE
    part.p_partkey = lineitem.l_partkey
    AND supplier.s_suppkey = lineitem.l_suppkey
    AND lineitem.l_orderkey = orders.o_orderkey
    AND orders.o_custkey = customer.c_custkey
    AND customer.c_nationkey = n1.n_nationkey
    AND n1.n_regionkey = region.r_regionkey
    AND region.r_name = 'AMERICA'
    AND supplier.s_nationkey = n2.n_nationkey
    AND orders.o_orderdate BETWEEN CAST('1995-01-01' AS Nullable(DATE)) AND CAST('1996-12-31' AS Nullable(DATE))
    AND part.p_type = 'ECONOMY ANODIZED STEEL'
) AS all_nations
GROUP BY
  all_nations.o_year
ORDER BY
  o_year;
