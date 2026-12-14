SELECT
  SUM(catalog_sales.cs_ext_discount_amt) AS "excess discount amount"
FROM catalog_sales AS catalog_sales, item AS item, date_dim AS date_dim
WHERE
  item.i_manufact_id = 977
  AND item.i_item_sk = catalog_sales.cs_item_sk
  AND date_dim.d_date BETWEEN '2000-01-27' AND CAST('2000-04-26' AS Nullable(DATE))
  AND date_dim.d_date_sk = catalog_sales.cs_sold_date_sk
  AND catalog_sales.cs_ext_discount_amt > (
    SELECT
      1.3 * AVG(catalog_sales.cs_ext_discount_amt) AS _col_0
    FROM catalog_sales AS catalog_sales, date_dim AS date_dim
    WHERE
      catalog_sales.cs_item_sk = item.i_item_sk
      AND date_dim.d_date BETWEEN '2000-01-27' AND CAST('2000-04-26' AS Nullable(DATE))
      AND date_dim.d_date_sk = catalog_sales.cs_sold_date_sk
  )
LIMIT 100;
