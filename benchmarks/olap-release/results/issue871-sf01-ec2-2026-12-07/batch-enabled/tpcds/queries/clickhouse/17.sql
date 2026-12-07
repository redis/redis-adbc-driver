SELECT
  item.i_item_id AS i_item_id,
  item.i_item_desc AS i_item_desc,
  store.s_state AS s_state,
  COUNT(store_sales.ss_quantity) AS store_sales_quantitycount,
  AVG(store_sales.ss_quantity) AS store_sales_quantityave,
  CASE
    WHEN COUNT(store_sales.ss_quantity) > 1
    THEN STDDEV_SAMP(store_sales.ss_quantity)
    ELSE NULL
  END AS store_sales_quantitystdev,
  CAST(CASE
    WHEN COUNT(store_sales.ss_quantity) > 1
    THEN STDDEV_SAMP(store_sales.ss_quantity)
    ELSE NULL
  END AS Nullable(Float64)) / AVG(store_sales.ss_quantity) AS store_sales_quantitycov,
  COUNT(store_returns.sr_return_quantity) AS store_returns_quantitycount,
  AVG(store_returns.sr_return_quantity) AS store_returns_quantityave,
  CASE
    WHEN COUNT(store_returns.sr_return_quantity) > 1
    THEN STDDEV_SAMP(store_returns.sr_return_quantity)
    ELSE NULL
  END AS store_returns_quantitystdev,
  CAST(CASE
    WHEN COUNT(store_returns.sr_return_quantity) > 1
    THEN STDDEV_SAMP(store_returns.sr_return_quantity)
    ELSE NULL
  END AS Nullable(Float64)) / AVG(store_returns.sr_return_quantity) AS store_returns_quantitycov,
  COUNT(catalog_sales.cs_quantity) AS catalog_sales_quantitycount,
  AVG(catalog_sales.cs_quantity) AS catalog_sales_quantityave,
  CASE
    WHEN COUNT(catalog_sales.cs_quantity) > 1
    THEN STDDEV_SAMP(catalog_sales.cs_quantity)
    ELSE NULL
  END AS catalog_sales_quantitystdev,
  CAST(CASE
    WHEN COUNT(catalog_sales.cs_quantity) > 1
    THEN STDDEV_SAMP(catalog_sales.cs_quantity)
    ELSE NULL
  END AS Nullable(Float64)) / AVG(catalog_sales.cs_quantity) AS catalog_sales_quantitycov
FROM store_sales AS store_sales, store_returns AS store_returns, catalog_sales AS catalog_sales, date_dim AS d1, date_dim AS d2, date_dim AS d3, store AS store, item AS item
WHERE
  d1.d_quarter_name = '2001Q1'
  AND d1.d_date_sk = store_sales.ss_sold_date_sk
  AND item.i_item_sk = store_sales.ss_item_sk
  AND store.s_store_sk = store_sales.ss_store_sk
  AND store_sales.ss_customer_sk = store_returns.sr_customer_sk
  AND store_sales.ss_item_sk = store_returns.sr_item_sk
  AND store_sales.ss_ticket_number = store_returns.sr_ticket_number
  AND store_returns.sr_returned_date_sk = d2.d_date_sk
  AND d2.d_quarter_name IN ('2001Q1', '2001Q2', '2001Q3')
  AND store_returns.sr_customer_sk = catalog_sales.cs_bill_customer_sk
  AND store_returns.sr_item_sk = catalog_sales.cs_item_sk
  AND catalog_sales.cs_sold_date_sk = d3.d_date_sk
  AND d3.d_quarter_name IN ('2001Q1', '2001Q2', '2001Q3')
GROUP BY
  item.i_item_id,
  item.i_item_desc,
  store.s_state
ORDER BY
  i_item_id NULLS FIRST,
  i_item_desc NULLS FIRST,
  s_state NULLS FIRST
LIMIT 100;
