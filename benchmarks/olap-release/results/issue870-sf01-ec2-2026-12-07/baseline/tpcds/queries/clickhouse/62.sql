SELECT
  sq1.w_substr AS w_substr,
  ship_mode.sm_type AS sm_type,
  web_site.web_name AS web_name,
  SUM(
    CASE
      WHEN (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk <= 30
      )
      THEN 1
      ELSE 0
    END
  ) AS "30 days",
  SUM(
    CASE
      WHEN (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk > 30
      )
      AND (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk <= 60
      )
      THEN 1
      ELSE 0
    END
  ) AS "31-60 days",
  SUM(
    CASE
      WHEN (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk > 60
      )
      AND (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk <= 90
      )
      THEN 1
      ELSE 0
    END
  ) AS "61-90 days",
  SUM(
    CASE
      WHEN (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk > 90
      )
      AND (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk <= 120
      )
      THEN 1
      ELSE 0
    END
  ) AS "91-120 days",
  SUM(
    CASE
      WHEN (
        web_sales.ws_ship_date_sk - web_sales.ws_sold_date_sk > 120
      )
      THEN 1
      ELSE 0
    END
  ) AS ">120 days"
FROM web_sales AS web_sales, (
  SELECT
    SUBSTRING(warehouse.w_warehouse_name, 1, 20) AS w_substr,
    warehouse.w_warehouse_sk AS w_warehouse_sk,
    warehouse.w_warehouse_id AS w_warehouse_id,
    warehouse.w_warehouse_name AS w_warehouse_name,
    warehouse.w_warehouse_sq_ft AS w_warehouse_sq_ft,
    warehouse.w_street_number AS w_street_number,
    warehouse.w_street_name AS w_street_name,
    warehouse.w_street_type AS w_street_type,
    warehouse.w_suite_number AS w_suite_number,
    warehouse.w_city AS w_city,
    warehouse.w_county AS w_county,
    warehouse.w_state AS w_state,
    warehouse.w_zip AS w_zip,
    warehouse.w_country AS w_country,
    warehouse.w_gmt_offset AS w_gmt_offset
  FROM warehouse AS warehouse
) AS sq1, ship_mode AS ship_mode, web_site AS web_site, date_dim AS date_dim
WHERE
  date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  AND web_sales.ws_ship_date_sk = date_dim.d_date_sk
  AND web_sales.ws_warehouse_sk = sq1.w_warehouse_sk
  AND web_sales.ws_ship_mode_sk = ship_mode.sm_ship_mode_sk
  AND web_sales.ws_web_site_sk = web_site.web_site_sk
GROUP BY
  sq1.w_substr,
  ship_mode.sm_type,
  web_site.web_name
ORDER BY
  w_substr NULLS FIRST,
  sm_type NULLS FIRST,
  web_name NULLS FIRST
LIMIT 100;
