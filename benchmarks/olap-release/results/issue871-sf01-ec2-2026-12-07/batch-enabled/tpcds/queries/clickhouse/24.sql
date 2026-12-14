WITH ssales AS (
  SELECT
    customer.c_last_name AS c_last_name,
    customer.c_first_name AS c_first_name,
    store.s_store_name AS s_store_name,
    customer_address.ca_state AS ca_state,
    store.s_state AS s_state,
    item.i_color AS i_color,
    item.i_current_price AS i_current_price,
    item.i_manager_id AS i_manager_id,
    item.i_units AS i_units,
    item.i_size AS i_size,
    SUM(store_sales.ss_net_paid) AS netpaid
  FROM store_sales AS store_sales, store_returns AS store_returns, store AS store, item AS item, customer AS customer, customer_address AS customer_address
  WHERE
    store_sales.ss_ticket_number = store_returns.sr_ticket_number
    AND store_sales.ss_item_sk = store_returns.sr_item_sk
    AND store_sales.ss_customer_sk = customer.c_customer_sk
    AND store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND customer.c_current_addr_sk = customer_address.ca_address_sk
    AND customer.c_birth_country <> UPPER(customer_address.ca_country)
    AND store.s_zip = customer_address.ca_zip
    AND store.s_market_id = 8
  GROUP BY
    customer.c_last_name,
    customer.c_first_name,
    store.s_store_name,
    customer_address.ca_state,
    store.s_state,
    item.i_color,
    item.i_current_price,
    item.i_manager_id,
    item.i_units,
    item.i_size
)
SELECT
  ssales.c_last_name AS c_last_name,
  ssales.c_first_name AS c_first_name,
  ssales.s_store_name AS s_store_name,
  SUM(ssales.netpaid) AS paid
FROM ssales AS ssales
WHERE
  ssales.i_color = 'peach'
GROUP BY
  ssales.c_last_name,
  ssales.c_first_name,
  ssales.s_store_name
HAVING
  SUM(ssales.netpaid) > (
    SELECT
      0.05 * AVG(ssales.netpaid) AS _col_0
    FROM ssales AS ssales
  )
ORDER BY
  c_last_name,
  c_first_name,
  s_store_name;
