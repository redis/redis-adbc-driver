SELECT
  customer.c_last_name AS c_last_name,
  customer.c_first_name AS c_first_name,
  current_addr.ca_city AS ca_city,
  dn.bought_city AS bought_city,
  dn.ss_ticket_number AS ss_ticket_number,
  dn.amt AS amt,
  dn.profit AS profit
FROM (
  SELECT
    store_sales.ss_ticket_number AS ss_ticket_number,
    store_sales.ss_customer_sk AS ss_customer_sk,
    customer_address.ca_city AS bought_city,
    SUM(store_sales.ss_coupon_amt) AS amt,
    SUM(store_sales.ss_net_profit) AS profit
  FROM store_sales AS store_sales, date_dim AS date_dim, store AS store, household_demographics AS household_demographics, customer_address AS customer_address
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_hdemo_sk = household_demographics.hd_demo_sk
    AND store_sales.ss_addr_sk = customer_address.ca_address_sk
    AND (
      household_demographics.hd_dep_count = 4
      OR household_demographics.hd_vehicle_count = 3
    )
    AND date_dim.d_dow IN (6, 0)
    AND date_dim.d_year IN (1999, 1999 + 1, 1999 + 2)
    AND store.s_city IN ('Fairview', 'Midway')
  GROUP BY
    store_sales.ss_ticket_number,
    store_sales.ss_customer_sk,
    store_sales.ss_addr_sk,
    customer_address.ca_city
) AS dn, customer AS customer, customer_address AS current_addr
WHERE
  dn.ss_customer_sk = customer.c_customer_sk
  AND customer.c_current_addr_sk = current_addr.ca_address_sk
  AND current_addr.ca_city <> dn.bought_city
ORDER BY
  c_last_name NULLS FIRST,
  c_first_name NULLS FIRST,
  ca_city NULLS FIRST,
  bought_city NULLS FIRST,
  ss_ticket_number NULLS FIRST
LIMIT 100;
