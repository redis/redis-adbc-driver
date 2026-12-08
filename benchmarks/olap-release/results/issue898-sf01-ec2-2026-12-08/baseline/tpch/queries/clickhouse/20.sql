SELECT
  supplier.s_name AS s_name,
  supplier.s_address AS s_address
FROM supplier AS supplier, nation AS nation
WHERE
  supplier.s_suppkey IN (
    SELECT
      partsupp.ps_suppkey AS ps_suppkey
    FROM partsupp AS partsupp
    WHERE
      partsupp.ps_partkey IN (
        SELECT
          part.p_partkey AS p_partkey
        FROM part AS part
        WHERE
          part.p_name LIKE 'forest%'
      )
      AND partsupp.ps_availqty > (
        SELECT
          0.5 * SUM(lineitem.l_quantity) AS _col_0
        FROM lineitem AS lineitem
        WHERE
          lineitem.l_partkey = partsupp.ps_partkey
          AND lineitem.l_suppkey = partsupp.ps_suppkey
          AND lineitem.l_shipdate >= CAST('1994-01-01' AS Nullable(DATE))
          AND lineitem.l_shipdate < CAST('1995-01-01' AS Nullable(DATE))
      )
  )
  AND supplier.s_nationkey = nation.n_nationkey
  AND nation.n_name = 'CANADA'
ORDER BY
  s_name;
