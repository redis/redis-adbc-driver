SELECT
  item.i_item_id AS i_item_id,
  item.i_item_desc AS i_item_desc,
  item.i_category AS i_category,
  item.i_class AS i_class,
  item.i_current_price AS i_current_price,
  SUM(store_sales.ss_ext_sales_price) AS itemrevenue,
  CAST(SUM(store_sales.ss_ext_sales_price) * 100.0000 AS Nullable(Float64)) / SUM(SUM(store_sales.ss_ext_sales_price)) OVER (PARTITION BY item.i_class) AS revenueratio
FROM store_sales AS store_sales, item AS item, date_dim AS date_dim
WHERE
  store_sales.ss_item_sk = item.i_item_sk
  AND item.i_category IN ('Sports', 'Books', 'Home')
  AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
  AND date_dim.d_date BETWEEN CAST('1999-02-22' AS Nullable(DATE)) AND CAST('1999-03-24' AS Nullable(DATE))
GROUP BY
  item.i_item_id,
  item.i_item_desc,
  item.i_category,
  item.i_class,
  item.i_current_price
ORDER BY
  i_category NULLS FIRST,
  i_class NULLS FIRST,
  i_item_id NULLS FIRST,
  i_item_desc NULLS FIRST,
  revenueratio NULLS FIRST;
