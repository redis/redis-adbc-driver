SELECT
  customer.c_customer_id AS customer_id,
  CONCAT(
    COALESCE(CONCAT(COALESCE(COALESCE(customer.c_last_name, ''), ''), ', '), ''),
    COALESCE(COALESCE(customer.c_first_name, ''), '')
  ) AS customername
FROM customer AS customer, customer_address AS customer_address, customer_demographics AS customer_demographics, household_demographics AS household_demographics, income_band AS income_band, store_returns AS store_returns
WHERE
  customer_address.ca_city = 'Edgewood'
  AND customer.c_current_addr_sk = customer_address.ca_address_sk
  AND income_band.ib_lower_bound >= 38128
  AND income_band.ib_upper_bound <= 38128 + 50000
  AND income_band.ib_income_band_sk = household_demographics.hd_income_band_sk
  AND customer_demographics.cd_demo_sk = customer.c_current_cdemo_sk
  AND household_demographics.hd_demo_sk = customer.c_current_hdemo_sk
  AND store_returns.sr_cdemo_sk = customer_demographics.cd_demo_sk
ORDER BY
  customer.c_customer_id NULLS FIRST
LIMIT 100;
