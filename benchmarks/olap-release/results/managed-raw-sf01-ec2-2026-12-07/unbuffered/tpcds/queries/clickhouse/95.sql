WITH ws_wh AS (
  SELECT
    ws1.ws_order_number AS ws_order_number,
    ws1.ws_warehouse_sk AS wh1,
    ws2.ws_warehouse_sk AS wh2
  FROM web_sales AS ws1, web_sales AS ws2
  WHERE
    ws1.ws_order_number = ws2.ws_order_number
    AND ws1.ws_warehouse_sk <> ws2.ws_warehouse_sk
)
SELECT
  COUNT(DISTINCT ws1.ws_order_number) AS "order count",
  SUM(ws1.ws_ext_ship_cost) AS "total shipping cost",
  SUM(ws1.ws_net_profit) AS "total net profit"
FROM web_sales AS ws1, date_dim AS date_dim, customer_address AS customer_address, web_site AS web_site
WHERE
  date_dim.d_date BETWEEN '1999-02-01' AND CAST('1999-04-02' AS Nullable(DATE))
  AND ws1.ws_ship_date_sk = date_dim.d_date_sk
  AND ws1.ws_ship_addr_sk = customer_address.ca_address_sk
  AND customer_address.ca_state = 'IL'
  AND ws1.ws_web_site_sk = web_site.web_site_sk
  AND web_site.web_company_name = 'pri'
  AND ws1.ws_order_number IN (
    SELECT
      ws_wh.ws_order_number AS ws_order_number
    FROM ws_wh AS ws_wh
  )
  AND ws1.ws_order_number IN (
    SELECT
      web_returns.wr_order_number AS wr_order_number
    FROM web_returns AS web_returns, ws_wh AS ws_wh
    WHERE
      web_returns.wr_order_number = ws_wh.ws_order_number
  )
ORDER BY
  COUNT(DISTINCT ws1.ws_order_number)
LIMIT 100;
