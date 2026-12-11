WITH v1 AS (
  SELECT
    item.i_category AS i_category,
    item.i_brand AS i_brand,
    store.s_store_name AS s_store_name,
    store.s_company_name AS s_company_name,
    date_dim.d_year AS d_year,
    date_dim.d_moy AS d_moy,
    SUM(store_sales.ss_sales_price) AS sum_sales,
    AVG(SUM(store_sales.ss_sales_price)) OVER (
      PARTITION BY item.i_category, item.i_brand, store.s_store_name, store.s_company_name, date_dim.d_year
    ) AS avg_monthly_sales,
    RANK() OVER (
      PARTITION BY item.i_category, item.i_brand, store.s_store_name, store.s_company_name
      ORDER BY date_dim.d_year, date_dim.d_moy
    ) AS rn
  FROM item AS item, store_sales AS store_sales, date_dim AS date_dim, store AS store
  WHERE
    store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND (
      date_dim.d_year = 1999
      OR (
        date_dim.d_year = 1999 - 1 AND date_dim.d_moy = 12
      )
      OR (
        date_dim.d_year = 1999 + 1 AND date_dim.d_moy = 1
      )
    )
  GROUP BY
    item.i_category,
    item.i_brand,
    store.s_store_name,
    store.s_company_name,
    date_dim.d_year,
    date_dim.d_moy
), v2 AS (
  SELECT
    v1.i_category AS i_category,
    v1.i_brand AS i_brand,
    v1.s_store_name AS s_store_name,
    v1.s_company_name AS s_company_name,
    v1.d_year AS d_year,
    v1.d_moy AS d_moy,
    v1.avg_monthly_sales AS avg_monthly_sales,
    v1.sum_sales AS sum_sales,
    v1_lag.sum_sales AS psum,
    v1_lead.sum_sales AS nsum
  FROM v1 AS v1, v1 AS v1_lag, v1 AS v1_lead
  WHERE
    v1.i_category = v1_lag.i_category
    AND v1.i_category = v1_lead.i_category
    AND v1.i_brand = v1_lag.i_brand
    AND v1.i_brand = v1_lead.i_brand
    AND v1.s_store_name = v1_lag.s_store_name
    AND v1.s_store_name = v1_lead.s_store_name
    AND v1.s_company_name = v1_lag.s_company_name
    AND v1.s_company_name = v1_lead.s_company_name
    AND v1.rn = v1_lag.rn + 1
    AND v1.rn = v1_lead.rn - 1
)
SELECT
  v2.i_category AS i_category,
  v2.i_brand AS i_brand,
  v2.s_store_name AS s_store_name,
  v2.s_company_name AS s_company_name,
  v2.d_year AS d_year,
  v2.d_moy AS d_moy,
  v2.avg_monthly_sales AS avg_monthly_sales,
  v2.sum_sales AS sum_sales,
  v2.psum AS psum,
  v2.nsum AS nsum
FROM v2 AS v2
WHERE
  v2.d_year = 1999
  AND v2.avg_monthly_sales > 0
  AND CASE
    WHEN v2.avg_monthly_sales > 0
    THEN CAST(ABS(v2.sum_sales - v2.avg_monthly_sales) AS Nullable(Float64)) / v2.avg_monthly_sales
    ELSE NULL
  END > 0.1
ORDER BY
  v2.sum_sales - v2.avg_monthly_sales,
  i_category,
  i_brand,
  s_store_name,
  s_company_name,
  d_year,
  d_moy,
  avg_monthly_sales,
  sum_sales,
  psum,
  nsum
LIMIT 100;
