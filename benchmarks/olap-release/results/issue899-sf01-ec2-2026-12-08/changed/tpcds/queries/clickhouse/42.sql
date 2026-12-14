SELECT
  dt.d_year AS d_year,
  item.i_category_id AS i_category_id,
  item.i_category AS i_category,
  SUM(store_sales.ss_ext_sales_price) AS _col_3
FROM date_dim AS dt, store_sales AS store_sales, item AS item
WHERE
  dt.d_date_sk = store_sales.ss_sold_date_sk
  AND store_sales.ss_item_sk = item.i_item_sk
  AND item.i_manager_id = 1
  AND dt.d_moy = 11
  AND dt.d_year = 2000
GROUP BY
  dt.d_year,
  item.i_category_id,
  item.i_category
ORDER BY
  _col_3 DESC,
  d_year,
  i_category_id,
  i_category
LIMIT 100;
