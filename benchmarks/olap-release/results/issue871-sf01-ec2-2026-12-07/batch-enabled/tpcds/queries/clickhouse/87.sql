SELECT
  COUNT(*) AS _col_0
FROM (
  (
    SELECT DISTINCT
      customer.c_last_name AS c_last_name,
      customer.c_first_name AS c_first_name,
      date_dim.d_date AS d_date
    FROM store_sales AS store_sales, date_dim AS date_dim, customer AS customer
    WHERE
      store_sales.ss_sold_date_sk = date_dim.d_date_sk
      AND store_sales.ss_customer_sk = customer.c_customer_sk
      AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  )
  EXCEPT DISTINCT
  (
    SELECT DISTINCT
      customer.c_last_name AS c_last_name,
      customer.c_first_name AS c_first_name,
      date_dim.d_date AS d_date
    FROM catalog_sales AS catalog_sales, date_dim AS date_dim, customer AS customer
    WHERE
      catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
      AND catalog_sales.cs_bill_customer_sk = customer.c_customer_sk
      AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  )
  EXCEPT DISTINCT
  (
    SELECT DISTINCT
      customer.c_last_name AS c_last_name,
      customer.c_first_name AS c_first_name,
      date_dim.d_date AS d_date
    FROM web_sales AS web_sales, date_dim AS date_dim, customer AS customer
    WHERE
      web_sales.ws_sold_date_sk = date_dim.d_date_sk
      AND web_sales.ws_bill_customer_sk = customer.c_customer_sk
      AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  )
) AS cool_cust;
