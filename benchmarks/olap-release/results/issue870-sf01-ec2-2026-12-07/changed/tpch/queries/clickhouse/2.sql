SELECT
  supplier.s_acctbal AS s_acctbal,
  supplier.s_name AS s_name,
  nation.n_name AS n_name,
  part.p_partkey AS p_partkey,
  part.p_mfgr AS p_mfgr,
  supplier.s_address AS s_address,
  supplier.s_phone AS s_phone,
  supplier.s_comment AS s_comment
FROM part AS part, supplier AS supplier, partsupp AS partsupp, nation AS nation, region AS region
WHERE
  part.p_partkey = partsupp.ps_partkey
  AND supplier.s_suppkey = partsupp.ps_suppkey
  AND part.p_size = 15
  AND part.p_type LIKE '%BRASS'
  AND supplier.s_nationkey = nation.n_nationkey
  AND nation.n_regionkey = region.r_regionkey
  AND region.r_name = 'EUROPE'
  AND partsupp.ps_supplycost = (
    SELECT
      MIN(partsupp.ps_supplycost) AS _col_0
    FROM partsupp AS partsupp, supplier AS supplier, nation AS nation, region AS region
    WHERE
      part.p_partkey = partsupp.ps_partkey
      AND supplier.s_suppkey = partsupp.ps_suppkey
      AND supplier.s_nationkey = nation.n_nationkey
      AND nation.n_regionkey = region.r_regionkey
      AND region.r_name = 'EUROPE'
  )
ORDER BY
  s_acctbal DESC,
  n_name,
  s_name,
  p_partkey
LIMIT 100;
