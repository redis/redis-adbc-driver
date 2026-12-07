WITH my_customers AS (
  SELECT DISTINCT
    customer.c_customer_sk AS c_customer_sk,
    customer.c_current_addr_sk AS c_current_addr_sk
  FROM (
    SELECT
      catalog_sales.cs_sold_date_sk AS sold_date_sk,
      catalog_sales.cs_bill_customer_sk AS customer_sk,
      catalog_sales.cs_item_sk AS item_sk
    FROM catalog_sales AS catalog_sales
    UNION ALL
    SELECT
      web_sales.ws_sold_date_sk AS sold_date_sk,
      web_sales.ws_bill_customer_sk AS customer_sk,
      web_sales.ws_item_sk AS item_sk
    FROM web_sales AS web_sales
  ) AS cs_or_ws_sales, item AS item, date_dim AS date_dim, customer AS customer
  WHERE
    cs_or_ws_sales.sold_date_sk = date_dim.d_date_sk
    AND cs_or_ws_sales.item_sk = item.i_item_sk
    AND item.i_category = 'Women'
    AND item.i_class = 'maternity'
    AND customer.c_customer_sk = cs_or_ws_sales.customer_sk
    AND date_dim.d_moy = 12
    AND date_dim.d_year = 1998
), my_revenue AS (
  SELECT
    my_customers.c_customer_sk AS c_customer_sk,
    SUM(store_sales.ss_ext_sales_price) AS revenue
  FROM my_customers AS my_customers, store_sales AS store_sales, customer_address AS customer_address, store AS store, date_dim AS date_dim
  WHERE
    my_customers.c_current_addr_sk = customer_address.ca_address_sk
    AND customer_address.ca_county = store.s_county
    AND customer_address.ca_state = store.s_state
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND my_customers.c_customer_sk = store_sales.ss_customer_sk
    AND date_dim.d_month_seq BETWEEN (
      SELECT DISTINCT
        date_dim.d_month_seq + 1 AS _col_0
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_year = 1998 AND date_dim.d_moy = 12
    ) AND (
      SELECT DISTINCT
        date_dim.d_month_seq + 3 AS _col_0
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_year = 1998 AND date_dim.d_moy = 12
    )
  GROUP BY
    my_customers.c_customer_sk
), segments AS (
  SELECT
    CAST(ROUND(CAST(my_revenue.revenue AS Nullable(Float64)) / 50) AS Nullable(Int32)) AS segment
  FROM my_revenue AS my_revenue
)
SELECT
  segments.segment AS segment,
  COUNT(*) AS num_customers,
  segments.segment * 50 AS segment_base
FROM segments AS segments
GROUP BY
  segments.segment
ORDER BY
  segment NULLS FIRST,
  num_customers NULLS FIRST,
  segment_base
LIMIT 100;
