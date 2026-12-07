SELECT
  tmp1.i_category AS i_category,
  tmp1.i_class AS i_class,
  tmp1.i_brand AS i_brand,
  tmp1.s_store_name AS s_store_name,
  tmp1.s_company_name AS s_company_name,
  tmp1.d_moy AS d_moy,
  tmp1.sum_sales AS sum_sales,
  tmp1.avg_monthly_sales AS avg_monthly_sales
FROM (
  SELECT
    item.i_category AS i_category,
    item.i_class AS i_class,
    item.i_brand AS i_brand,
    store.s_store_name AS s_store_name,
    store.s_company_name AS s_company_name,
    date_dim.d_moy AS d_moy,
    SUM(store_sales.ss_sales_price) AS sum_sales,
    AVG(SUM(store_sales.ss_sales_price)) OVER (
      PARTITION BY item.i_category, item.i_brand, store.s_store_name, store.s_company_name
    ) AS avg_monthly_sales
  FROM item AS item, store_sales AS store_sales, date_dim AS date_dim, store AS store
  WHERE
    store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND date_dim.d_year = 1999
    AND (
      (
        item.i_category IN ('Books', 'Electronics', 'Sports')
        AND item.i_class IN ('computers', 'stereo', 'football')
      )
      OR (
        item.i_category IN ('Men', 'Jewelry', 'Women')
        AND item.i_class IN ('shirts', 'birdal', 'dresses')
      )
    )
  GROUP BY
    item.i_category,
    item.i_class,
    item.i_brand,
    store.s_store_name,
    store.s_company_name,
    date_dim.d_moy
) AS tmp1
WHERE
  CASE
    WHEN (
      tmp1.avg_monthly_sales <> 0
    )
    THEN (
      CAST(ABS(tmp1.sum_sales - tmp1.avg_monthly_sales) AS Nullable(Float64)) / tmp1.avg_monthly_sales
    )
    ELSE NULL
  END > 0.1
ORDER BY
  tmp1.sum_sales - tmp1.avg_monthly_sales,
  tmp1.s_store_name,
  i_category,
  i_class,
  i_brand,
  s_company_name,
  d_moy,
  sum_sales,
  avg_monthly_sales
LIMIT 100;
