SELECT
  customer.c_last_name AS c_last_name,
  customer.c_first_name AS c_first_name,
  SUBSTRING(ms.s_city, 1, 30) AS _col_2,
  ms.ss_ticket_number AS ss_ticket_number,
  ms.amt AS amt,
  ms.profit AS profit
FROM (
  SELECT
    store_sales.ss_ticket_number AS ss_ticket_number,
    store_sales.ss_customer_sk AS ss_customer_sk,
    store.s_city AS s_city,
    SUM(store_sales.ss_coupon_amt) AS amt,
    SUM(store_sales.ss_net_profit) AS profit
  FROM store_sales AS store_sales, date_dim AS date_dim, store AS store, household_demographics AS household_demographics
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_hdemo_sk = household_demographics.hd_demo_sk
    AND (
      household_demographics.hd_dep_count = 6
      OR household_demographics.hd_vehicle_count > 2
    )
    AND date_dim.d_dow = 1
    AND date_dim.d_year IN (1999, 1999 + 1, 1999 + 2)
    AND store.s_number_employees BETWEEN 200 AND 295
  GROUP BY
    store_sales.ss_ticket_number,
    store_sales.ss_customer_sk,
    store_sales.ss_addr_sk,
    store.s_city
) AS ms, customer AS customer
WHERE
  ms.ss_customer_sk = customer.c_customer_sk
ORDER BY
  c_last_name NULLS FIRST,
  c_first_name NULLS FIRST,
  SUBSTRING(ms.s_city, 1, 30) NULLS FIRST,
  profit NULLS FIRST,
  ss_ticket_number
LIMIT 100;
