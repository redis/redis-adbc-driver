SELECT
  SUM(lineorder.lo_extendedprice * lineorder.lo_discount) AS revenue
FROM lineorder AS lineorder, date_ AS date_
WHERE
  lineorder.lo_orderdate = date_.d_datekey
  AND date_.d_year = 1993
  AND lineorder.lo_discount BETWEEN 1 AND 3
  AND lineorder.lo_quantity < 25;
