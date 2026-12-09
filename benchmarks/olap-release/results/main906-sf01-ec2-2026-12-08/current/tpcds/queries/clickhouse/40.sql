SELECT
  warehouse.w_state AS w_state,
  item.i_item_id AS i_item_id,
  SUM(
    CASE
      WHEN (
        CAST(date_dim.d_date AS Nullable(DATE)) < CAST('2000-03-11' AS Nullable(DATE))
      )
      THEN catalog_sales.cs_sales_price - COALESCE(catalog_returns.cr_refunded_cash, 0)
      ELSE 0
    END
  ) AS sales_before,
  SUM(
    CASE
      WHEN (
        CAST(date_dim.d_date AS Nullable(DATE)) >= CAST('2000-03-11' AS Nullable(DATE))
      )
      THEN catalog_sales.cs_sales_price - COALESCE(catalog_returns.cr_refunded_cash, 0)
      ELSE 0
    END
  ) AS sales_after
FROM catalog_sales AS catalog_sales
LEFT OUTER JOIN catalog_returns AS catalog_returns
  ON (
    catalog_sales.cs_order_number = catalog_returns.cr_order_number
    AND catalog_sales.cs_item_sk = catalog_returns.cr_item_sk
  ), warehouse AS warehouse, item AS item, date_dim AS date_dim
WHERE
  item.i_current_price BETWEEN 0.99 AND 1.49
  AND item.i_item_sk = catalog_sales.cs_item_sk
  AND catalog_sales.cs_warehouse_sk = warehouse.w_warehouse_sk
  AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
  AND date_dim.d_date BETWEEN CAST('2000-02-10' AS Nullable(DATE)) AND CAST('2000-04-10' AS Nullable(DATE))
GROUP BY
  warehouse.w_state,
  item.i_item_id
ORDER BY
  w_state,
  i_item_id
LIMIT 100;
