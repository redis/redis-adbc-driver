SELECT
  customer.c_last_name AS c_last_name,
  customer.c_first_name AS c_first_name,
  current_addr.ca_city AS ca_city,
  dn.bought_city AS bought_city,
  dn.ss_ticket_number AS ss_ticket_number,
  dn.extended_price AS extended_price,
  dn.extended_tax AS extended_tax,
  dn.list_price AS list_price
FROM (
  SELECT
    store_sales.ss_ticket_number AS ss_ticket_number,
    store_sales.ss_customer_sk AS ss_customer_sk,
    customer_address.ca_city AS bought_city,
    SUM(store_sales.ss_ext_sales_price) AS extended_price,
    SUM(store_sales.ss_ext_list_price) AS list_price,
    SUM(store_sales.ss_ext_tax) AS extended_tax
  FROM store_sales AS store_sales, date_dim AS date_dim, store AS store, household_demographics AS household_demographics, customer_address AS customer_address
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_hdemo_sk = household_demographics.hd_demo_sk
    AND store_sales.ss_addr_sk = customer_address.ca_address_sk
    AND date_dim.d_dom BETWEEN 1 AND 2
    AND (
      household_demographics.hd_dep_count = 4
      OR household_demographics.hd_vehicle_count = 3
    )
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
  ss_ticket_number NULLS FIRST
LIMIT 100;
