SELECT
  supplier.s_name AS s_name,
  COUNT(*) AS numwait
FROM supplier AS supplier, lineitem AS l1, orders AS orders, nation AS nation
WHERE
  supplier.s_suppkey = l1.l_suppkey
  AND orders.o_orderkey = l1.l_orderkey
  AND orders.o_orderstatus = 'F'
  AND l1.l_receiptdate > l1.l_commitdate
  AND EXISTS(
    SELECT
      l2.l_orderkey AS l_orderkey,
      l2.l_partkey AS l_partkey,
      l2.l_suppkey AS l_suppkey,
      l2.l_linenumber AS l_linenumber,
      l2.l_quantity AS l_quantity,
      l2.l_extendedprice AS l_extendedprice,
      l2.l_discount AS l_discount,
      l2.l_tax AS l_tax,
      l2.l_returnflag AS l_returnflag,
      l2.l_linestatus AS l_linestatus,
      l2.l_shipdate AS l_shipdate,
      l2.l_commitdate AS l_commitdate,
      l2.l_receiptdate AS l_receiptdate,
      l2.l_shipinstruct AS l_shipinstruct,
      l2.l_shipmode AS l_shipmode,
      l2.l_comment AS l_comment
    FROM lineitem AS l2
    WHERE
      l2.l_orderkey = l1.l_orderkey AND l2.l_suppkey <> l1.l_suppkey
  )
  AND NOT EXISTS(
    SELECT
      l3.l_orderkey AS l_orderkey,
      l3.l_partkey AS l_partkey,
      l3.l_suppkey AS l_suppkey,
      l3.l_linenumber AS l_linenumber,
      l3.l_quantity AS l_quantity,
      l3.l_extendedprice AS l_extendedprice,
      l3.l_discount AS l_discount,
      l3.l_tax AS l_tax,
      l3.l_returnflag AS l_returnflag,
      l3.l_linestatus AS l_linestatus,
      l3.l_shipdate AS l_shipdate,
      l3.l_commitdate AS l_commitdate,
      l3.l_receiptdate AS l_receiptdate,
      l3.l_shipinstruct AS l_shipinstruct,
      l3.l_shipmode AS l_shipmode,
      l3.l_comment AS l_comment
    FROM lineitem AS l3
    WHERE
      l3.l_orderkey = l1.l_orderkey
      AND l3.l_suppkey <> l1.l_suppkey
      AND l3.l_receiptdate > l3.l_commitdate
  )
  AND supplier.s_nationkey = nation.n_nationkey
  AND nation.n_name = 'SAUDI ARABIA'
GROUP BY
  supplier.s_name
ORDER BY
  numwait DESC,
  s_name
LIMIT 100;
