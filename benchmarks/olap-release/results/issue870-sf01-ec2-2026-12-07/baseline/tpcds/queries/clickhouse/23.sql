WITH frequent_ss_items AS (
  SELECT
    sq1.itemdesc AS itemdesc,
    sq1.i_item_sk AS item_sk,
    date_dim.d_date AS solddate,
    COUNT(*) AS cnt
  FROM store_sales AS store_sales, date_dim AS date_dim, (
    SELECT
      SUBSTRING(item.i_item_desc, 1, 30) AS itemdesc,
      item.i_item_sk AS i_item_sk,
      item.i_item_id AS i_item_id,
      item.i_rec_start_date AS i_rec_start_date,
      item.i_rec_end_date AS i_rec_end_date,
      item.i_item_desc AS i_item_desc,
      item.i_current_price AS i_current_price,
      item.i_wholesale_cost AS i_wholesale_cost,
      item.i_brand_id AS i_brand_id,
      item.i_brand AS i_brand,
      item.i_class_id AS i_class_id,
      item.i_class AS i_class,
      item.i_category_id AS i_category_id,
      item.i_category AS i_category,
      item.i_manufact_id AS i_manufact_id,
      item.i_manufact AS i_manufact,
      item.i_size AS i_size,
      item.i_formulation AS i_formulation,
      item.i_color AS i_color,
      item.i_units AS i_units,
      item.i_container AS i_container,
      item.i_manager_id AS i_manager_id,
      item.i_product_name AS i_product_name
    FROM item AS item
  ) AS sq1
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_item_sk = sq1.i_item_sk
    AND date_dim.d_year IN (2000, 2000 + 1, 2000 + 2, 2000 + 3)
  GROUP BY
    sq1.itemdesc,
    sq1.i_item_sk,
    date_dim.d_date
  HAVING
    COUNT(*) > 4
), max_store_sales AS (
  SELECT
    MAX(sq2.csales) AS tpcds_cmax
  FROM (
    SELECT
      customer.c_customer_sk AS c_customer_sk,
      SUM(store_sales.ss_quantity * store_sales.ss_sales_price) AS csales
    FROM store_sales AS store_sales, customer AS customer, date_dim AS date_dim
    WHERE
      store_sales.ss_customer_sk = customer.c_customer_sk
      AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
      AND date_dim.d_year IN (2000, 2000 + 1, 2000 + 2, 2000 + 3)
    GROUP BY
      customer.c_customer_sk
  ) AS sq2
), best_ss_customer AS (
  SELECT
    customer.c_customer_sk AS c_customer_sk,
    SUM(store_sales.ss_quantity * store_sales.ss_sales_price) AS ssales
  FROM store_sales AS store_sales, customer AS customer, max_store_sales AS max_store_sales
  WHERE
    store_sales.ss_customer_sk = customer.c_customer_sk
  GROUP BY
    customer.c_customer_sk
  HAVING
    SUM(store_sales.ss_quantity * store_sales.ss_sales_price) > (
      CAST(50 AS Nullable(Float64)) / 100.0
    ) * MAX(max_store_sales.tpcds_cmax)
)
SELECT
  sq3.c_last_name AS c_last_name,
  sq3.c_first_name AS c_first_name,
  sq3.sales AS sales
FROM (
  SELECT
    customer.c_last_name AS c_last_name,
    customer.c_first_name AS c_first_name,
    SUM(catalog_sales.cs_quantity * catalog_sales.cs_list_price) AS sales
  FROM catalog_sales AS catalog_sales, customer AS customer, date_dim AS date_dim, best_ss_customer AS best_ss_customer
  WHERE
    date_dim.d_year = 2000
    AND date_dim.d_moy = 2
    AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND catalog_sales.cs_bill_customer_sk = best_ss_customer.c_customer_sk
    AND catalog_sales.cs_bill_customer_sk = customer.c_customer_sk
    AND catalog_sales.cs_item_sk IN (
      SELECT
        frequent_ss_items.item_sk AS item_sk
      FROM frequent_ss_items AS frequent_ss_items
    )
  GROUP BY
    customer.c_last_name,
    customer.c_first_name
  UNION ALL
  SELECT
    customer.c_last_name AS c_last_name,
    customer.c_first_name AS c_first_name,
    SUM(web_sales.ws_quantity * web_sales.ws_list_price) AS sales
  FROM web_sales AS web_sales, customer AS customer, date_dim AS date_dim, best_ss_customer AS best_ss_customer
  WHERE
    date_dim.d_year = 2000
    AND date_dim.d_moy = 2
    AND web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND web_sales.ws_bill_customer_sk = best_ss_customer.c_customer_sk
    AND web_sales.ws_bill_customer_sk = customer.c_customer_sk
    AND web_sales.ws_item_sk IN (
      SELECT
        frequent_ss_items.item_sk AS item_sk
      FROM frequent_ss_items AS frequent_ss_items
    )
  GROUP BY
    customer.c_last_name,
    customer.c_first_name
) AS sq3
ORDER BY
  c_last_name NULLS FIRST,
  c_first_name NULLS FIRST,
  sales NULLS FIRST
LIMIT 100;
