SELECT
  SUM(lineorder.lo_extendedprice * lineorder.lo_discount) AS revenue
FROM lineorder AS lineorder, date_ AS date_
WHERE
  lineorder.lo_orderdate = date_.d_datekey
  AND date_.d_yearmonthnum = 199401
  AND lineorder.lo_discount BETWEEN 4 AND 6
  AND lineorder.lo_quantity BETWEEN 26 AND 35;
