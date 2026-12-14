SELECT
  CAST(100.00 * SUM(
    CASE
      WHEN part.p_type LIKE 'PROMO%'
      THEN lineitem.l_extendedprice * (
        1 - lineitem.l_discount
      )
      ELSE 0
    END
  ) AS Nullable(Float64)) / SUM(lineitem.l_extendedprice * (
    1 - lineitem.l_discount
  )) AS promo_revenue
FROM lineitem AS lineitem, part AS part
WHERE
  lineitem.l_partkey = part.p_partkey
  AND lineitem.l_shipdate >= CAST('1995-09-01' AS Nullable(DATE))
  AND lineitem.l_shipdate < CAST('1995-10-01' AS Nullable(DATE));
