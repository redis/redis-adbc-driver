WITH ss AS (
  SELECT
    customer_address.ca_county AS ca_county,
    date_dim.d_qoy AS d_qoy,
    date_dim.d_year AS d_year,
    SUM(store_sales.ss_ext_sales_price) AS store_sales
  FROM store_sales AS store_sales, date_dim AS date_dim, customer_address AS customer_address
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_addr_sk = customer_address.ca_address_sk
  GROUP BY
    customer_address.ca_county,
    date_dim.d_qoy,
    date_dim.d_year
), ws AS (
  SELECT
    customer_address.ca_county AS ca_county,
    date_dim.d_qoy AS d_qoy,
    date_dim.d_year AS d_year,
    SUM(web_sales.ws_ext_sales_price) AS web_sales
  FROM web_sales AS web_sales, date_dim AS date_dim, customer_address AS customer_address
  WHERE
    web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND web_sales.ws_bill_addr_sk = customer_address.ca_address_sk
  GROUP BY
    customer_address.ca_county,
    date_dim.d_qoy,
    date_dim.d_year
)
SELECT
  ss1.ca_county AS ca_county,
  ss1.d_year AS d_year,
  CAST((
    ws2.web_sales * 1.0000
  ) AS Nullable(Float64)) / ws1.web_sales AS web_q1_q2_increase,
  CAST((
    ss2.store_sales * 1.0000
  ) AS Nullable(Float64)) / ss1.store_sales AS store_q1_q2_increase,
  CAST((
    ws3.web_sales * 1.0000
  ) AS Nullable(Float64)) / ws2.web_sales AS web_q2_q3_increase,
  CAST((
    ss3.store_sales * 1.0000
  ) AS Nullable(Float64)) / ss2.store_sales AS store_q2_q3_increase
FROM ss AS ss1, ss AS ss2, ss AS ss3, ws AS ws1, ws AS ws2, ws AS ws3
WHERE
  ss1.d_qoy = 1
  AND ss1.d_year = 2000
  AND ss1.ca_county = ss2.ca_county
  AND ss2.d_qoy = 2
  AND ss2.d_year = 2000
  AND ss2.ca_county = ss3.ca_county
  AND ss3.d_qoy = 3
  AND ss3.d_year = 2000
  AND ss1.ca_county = ws1.ca_county
  AND ws1.d_qoy = 1
  AND ws1.d_year = 2000
  AND ws1.ca_county = ws2.ca_county
  AND ws2.d_qoy = 2
  AND ws2.d_year = 2000
  AND ws1.ca_county = ws3.ca_county
  AND ws3.d_qoy = 3
  AND ws3.d_year = 2000
  AND CASE
    WHEN ws1.web_sales > 0
    THEN CAST((
      ws2.web_sales * 1.0000
    ) AS Nullable(Float64)) / ws1.web_sales
    ELSE NULL
  END > CASE
    WHEN ss1.store_sales > 0
    THEN CAST((
      ss2.store_sales * 1.0000
    ) AS Nullable(Float64)) / ss1.store_sales
    ELSE NULL
  END
  AND CASE
    WHEN ws2.web_sales > 0
    THEN CAST((
      ws3.web_sales * 1.0000
    ) AS Nullable(Float64)) / ws2.web_sales
    ELSE NULL
  END > CASE
    WHEN ss2.store_sales > 0
    THEN CAST((
      ss3.store_sales * 1.0000
    ) AS Nullable(Float64)) / ss2.store_sales
    ELSE NULL
  END
ORDER BY
  ss1.ca_county;
