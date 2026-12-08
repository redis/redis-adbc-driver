SELECT
  CAST(SUM(lineitem.l_extendedprice) AS Nullable(Float64)) / 7.0 AS avg_yearly
FROM lineitem AS lineitem, part AS part
WHERE
  part.p_partkey = lineitem.l_partkey
  AND part.p_brand = 'Brand#23'
  AND part.p_container = 'MED BOX'
  AND lineitem.l_quantity < (
    SELECT
      0.2 * AVG(lineitem.l_quantity) AS _col_0
    FROM lineitem AS lineitem
    WHERE
      lineitem.l_partkey = part.p_partkey
  );
