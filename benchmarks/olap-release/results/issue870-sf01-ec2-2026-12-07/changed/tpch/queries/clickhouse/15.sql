WITH revenue AS (
  SELECT
    lineitem.l_suppkey AS supplier_no,
    SUM(lineitem.l_extendedprice * (
      1 - lineitem.l_discount
    )) AS total_revenue
  FROM lineitem AS lineitem
  WHERE
    lineitem.l_shipdate >= CAST('1996-01-01' AS Nullable(DATE))
    AND lineitem.l_shipdate < CAST('1996-04-01' AS Nullable(DATE))
  GROUP BY
    lineitem.l_suppkey
)
SELECT
  supplier.s_suppkey AS s_suppkey,
  supplier.s_name AS s_name,
  supplier.s_address AS s_address,
  supplier.s_phone AS s_phone,
  revenue.total_revenue AS total_revenue
FROM supplier AS supplier, revenue AS revenue
WHERE
  supplier.s_suppkey = revenue.supplier_no
  AND revenue.total_revenue = (
    SELECT
      MAX(revenue.total_revenue) AS _col_0
    FROM revenue AS revenue
  )
ORDER BY
  s_suppkey;
