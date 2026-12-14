SELECT
  store.s_store_name AS s_store_name,
  item.i_item_desc AS i_item_desc,
  sc.revenue AS revenue,
  item.i_current_price AS i_current_price,
  item.i_wholesale_cost AS i_wholesale_cost,
  item.i_brand AS i_brand
FROM store AS store, item AS item, (
  SELECT
    sa.ss_store_sk AS ss_store_sk,
    AVG(sa.revenue) AS ave
  FROM (
    SELECT
      store_sales.ss_store_sk AS ss_store_sk,
      store_sales.ss_item_sk AS ss_item_sk,
      SUM(store_sales.ss_sales_price) AS revenue
    FROM store_sales AS store_sales, date_dim AS date_dim
    WHERE
      store_sales.ss_sold_date_sk = date_dim.d_date_sk
      AND date_dim.d_month_seq BETWEEN 1176 AND 1176 + 11
    GROUP BY
      store_sales.ss_store_sk,
      store_sales.ss_item_sk
  ) AS sa
  GROUP BY
    sa.ss_store_sk
) AS sb, (
  SELECT
    store_sales.ss_store_sk AS ss_store_sk,
    store_sales.ss_item_sk AS ss_item_sk,
    SUM(store_sales.ss_sales_price) AS revenue
  FROM store_sales AS store_sales, date_dim AS date_dim
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_month_seq BETWEEN 1176 AND 1176 + 11
  GROUP BY
    store_sales.ss_store_sk,
    store_sales.ss_item_sk
) AS sc
WHERE
  sb.ss_store_sk = sc.ss_store_sk
  AND sc.revenue <= 0.1 * sb.ave
  AND store.s_store_sk = sc.ss_store_sk
  AND item.i_item_sk = sc.ss_item_sk
ORDER BY
  s_store_name NULLS FIRST,
  i_item_desc NULLS FIRST,
  store.s_store_sk NULLS FIRST,
  item.i_item_sk NULLS FIRST
LIMIT 100;
