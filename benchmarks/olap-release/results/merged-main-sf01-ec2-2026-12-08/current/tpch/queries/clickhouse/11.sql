SELECT
  partsupp.ps_partkey AS ps_partkey,
  SUM(partsupp.ps_supplycost * partsupp.ps_availqty) AS value
FROM partsupp AS partsupp, supplier AS supplier, nation AS nation
WHERE
  partsupp.ps_suppkey = supplier.s_suppkey
  AND supplier.s_nationkey = nation.n_nationkey
  AND nation.n_name = 'GERMANY'
GROUP BY
  partsupp.ps_partkey
HAVING
  SUM(partsupp.ps_supplycost * partsupp.ps_availqty) > (
    SELECT
      SUM(partsupp.ps_supplycost * partsupp.ps_availqty) * 0.0001000000 AS _col_0
    FROM partsupp AS partsupp, supplier AS supplier, nation AS nation
    WHERE
      partsupp.ps_suppkey = supplier.s_suppkey
      AND supplier.s_nationkey = nation.n_nationkey
      AND nation.n_name = 'GERMANY'
  )
ORDER BY
  value DESC;
