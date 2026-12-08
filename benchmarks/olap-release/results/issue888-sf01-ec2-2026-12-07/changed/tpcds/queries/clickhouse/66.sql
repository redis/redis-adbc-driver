SELECT
  x.w_warehouse_name AS w_warehouse_name,
  x.w_warehouse_sq_ft AS w_warehouse_sq_ft,
  x.w_city AS w_city,
  x.w_county AS w_county,
  x.w_state AS w_state,
  x.w_country AS w_country,
  x.ship_carriers AS ship_carriers,
  x.year_ AS year_,
  SUM(x.jan_sales) AS jan_sales,
  SUM(x.feb_sales) AS feb_sales,
  SUM(x.mar_sales) AS mar_sales,
  SUM(x.apr_sales) AS apr_sales,
  SUM(x.may_sales) AS may_sales,
  SUM(x.jun_sales) AS jun_sales,
  SUM(x.jul_sales) AS jul_sales,
  SUM(x.aug_sales) AS aug_sales,
  SUM(x.sep_sales) AS sep_sales,
  SUM(x.oct_sales) AS oct_sales,
  SUM(x.nov_sales) AS nov_sales,
  SUM(x.dec_sales) AS dec_sales,
  SUM(CAST(x.jan_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS jan_sales_per_sq_foot,
  SUM(CAST(x.feb_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS feb_sales_per_sq_foot,
  SUM(CAST(x.mar_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS mar_sales_per_sq_foot,
  SUM(CAST(x.apr_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS apr_sales_per_sq_foot,
  SUM(CAST(x.may_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS may_sales_per_sq_foot,
  SUM(CAST(x.jun_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS jun_sales_per_sq_foot,
  SUM(CAST(x.jul_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS jul_sales_per_sq_foot,
  SUM(CAST(x.aug_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS aug_sales_per_sq_foot,
  SUM(CAST(x.sep_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS sep_sales_per_sq_foot,
  SUM(CAST(x.oct_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS oct_sales_per_sq_foot,
  SUM(CAST(x.nov_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS nov_sales_per_sq_foot,
  SUM(CAST(x.dec_sales AS Nullable(Float64)) / x.w_warehouse_sq_ft) AS dec_sales_per_sq_foot,
  SUM(x.jan_net) AS jan_net,
  SUM(x.feb_net) AS feb_net,
  SUM(x.mar_net) AS mar_net,
  SUM(x.apr_net) AS apr_net,
  SUM(x.may_net) AS may_net,
  SUM(x.jun_net) AS jun_net,
  SUM(x.jul_net) AS jul_net,
  SUM(x.aug_net) AS aug_net,
  SUM(x.sep_net) AS sep_net,
  SUM(x.oct_net) AS oct_net,
  SUM(x.nov_net) AS nov_net,
  SUM(x.dec_net) AS dec_net
FROM (
  SELECT
    warehouse.w_warehouse_name AS w_warehouse_name,
    warehouse.w_warehouse_sq_ft AS w_warehouse_sq_ft,
    warehouse.w_city AS w_city,
    warehouse.w_county AS w_county,
    warehouse.w_state AS w_state,
    warehouse.w_country AS w_country,
    'DHL,BARIAN' AS ship_carriers,
    date_dim.d_year AS year_,
    SUM(
      CASE
        WHEN date_dim.d_moy = 1
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jan_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 2
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS feb_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 3
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS mar_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 4
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS apr_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 5
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS may_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 6
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jun_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 7
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jul_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 8
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS aug_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 9
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS sep_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 10
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS oct_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 11
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS nov_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 12
        THEN web_sales.ws_ext_sales_price * web_sales.ws_quantity
        ELSE 0
      END
    ) AS dec_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 1
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jan_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 2
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS feb_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 3
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS mar_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 4
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS apr_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 5
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS may_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 6
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jun_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 7
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS jul_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 8
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS aug_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 9
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS sep_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 10
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS oct_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 11
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS nov_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 12
        THEN web_sales.ws_net_paid * web_sales.ws_quantity
        ELSE 0
      END
    ) AS dec_net
  FROM web_sales AS web_sales, warehouse AS warehouse, date_dim AS date_dim, time_dim AS time_dim, ship_mode AS ship_mode
  WHERE
    web_sales.ws_warehouse_sk = warehouse.w_warehouse_sk
    AND web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND web_sales.ws_sold_time_sk = time_dim.t_time_sk
    AND web_sales.ws_ship_mode_sk = ship_mode.sm_ship_mode_sk
    AND date_dim.d_year = 2001
    AND time_dim.t_time BETWEEN 30838 AND 30838 + 28800
    AND ship_mode.sm_carrier IN ('DHL', 'BARIAN')
  GROUP BY
    warehouse.w_warehouse_name,
    warehouse.w_warehouse_sq_ft,
    warehouse.w_city,
    warehouse.w_county,
    warehouse.w_state,
    warehouse.w_country,
    date_dim.d_year
  UNION ALL
  SELECT
    warehouse.w_warehouse_name AS w_warehouse_name,
    warehouse.w_warehouse_sq_ft AS w_warehouse_sq_ft,
    warehouse.w_city AS w_city,
    warehouse.w_county AS w_county,
    warehouse.w_state AS w_state,
    warehouse.w_country AS w_country,
    'DHL,BARIAN' AS ship_carriers,
    date_dim.d_year AS year_,
    SUM(
      CASE
        WHEN date_dim.d_moy = 1
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jan_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 2
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS feb_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 3
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS mar_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 4
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS apr_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 5
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS may_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 6
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jun_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 7
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jul_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 8
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS aug_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 9
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS sep_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 10
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS oct_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 11
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS nov_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 12
        THEN catalog_sales.cs_sales_price * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS dec_sales,
    SUM(
      CASE
        WHEN date_dim.d_moy = 1
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jan_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 2
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS feb_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 3
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS mar_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 4
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS apr_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 5
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS may_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 6
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jun_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 7
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS jul_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 8
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS aug_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 9
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS sep_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 10
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS oct_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 11
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS nov_net,
    SUM(
      CASE
        WHEN date_dim.d_moy = 12
        THEN catalog_sales.cs_net_paid_inc_tax * catalog_sales.cs_quantity
        ELSE 0
      END
    ) AS dec_net
  FROM catalog_sales AS catalog_sales, warehouse AS warehouse, date_dim AS date_dim, time_dim AS time_dim, ship_mode AS ship_mode
  WHERE
    catalog_sales.cs_warehouse_sk = warehouse.w_warehouse_sk
    AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND catalog_sales.cs_sold_time_sk = time_dim.t_time_sk
    AND catalog_sales.cs_ship_mode_sk = ship_mode.sm_ship_mode_sk
    AND date_dim.d_year = 2001
    AND time_dim.t_time BETWEEN 30838 AND 30838 + 28800
    AND ship_mode.sm_carrier IN ('DHL', 'BARIAN')
  GROUP BY
    warehouse.w_warehouse_name,
    warehouse.w_warehouse_sq_ft,
    warehouse.w_city,
    warehouse.w_county,
    warehouse.w_state,
    warehouse.w_country,
    date_dim.d_year
) AS x
GROUP BY
  x.w_warehouse_name,
  x.w_warehouse_sq_ft,
  x.w_city,
  x.w_county,
  x.w_state,
  x.w_country,
  x.ship_carriers,
  x.year_
ORDER BY
  w_warehouse_name NULLS FIRST
LIMIT 100;
