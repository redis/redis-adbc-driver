SELECT
  SUM(lineorder.lo_extendedprice * lineorder.lo_discount) AS revenue
FROM lineorder AS lineorder, date_ AS date_
WHERE
  lineorder.lo_orderdate = date_.d_datekey
  AND date_.d_weeknuminyear = 6
  AND date_.d_year = 1994
  AND lineorder.lo_discount BETWEEN 5 AND 7
  AND lineorder.lo_quantity BETWEEN 36 AND 40;
