WITH customer_total_return AS (
  SELECT
    web_returns.wr_returning_customer_sk AS ctr_customer_sk,
    customer_address.ca_state AS ctr_state,
    SUM(web_returns.wr_return_amt) AS ctr_total_return
  FROM web_returns AS web_returns, date_dim AS date_dim, customer_address AS customer_address
  WHERE
    web_returns.wr_returned_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 2002
    AND web_returns.wr_returning_addr_sk = customer_address.ca_address_sk
  GROUP BY
    web_returns.wr_returning_customer_sk,
    customer_address.ca_state
)
SELECT
  customer.c_customer_id AS c_customer_id,
  customer.c_salutation AS c_salutation,
  customer.c_first_name AS c_first_name,
  customer.c_last_name AS c_last_name,
  customer.c_preferred_cust_flag AS c_preferred_cust_flag,
  customer.c_birth_day AS c_birth_day,
  customer.c_birth_month AS c_birth_month,
  customer.c_birth_year AS c_birth_year,
  customer.c_birth_country AS c_birth_country,
  customer.c_login AS c_login,
  customer.c_email_address AS c_email_address,
  customer.c_last_review_date_sk AS c_last_review_date_sk,
  ctr1.ctr_total_return AS ctr_total_return
FROM customer_total_return AS ctr1, customer_address AS customer_address, customer AS customer
WHERE
  ctr1.ctr_total_return > (
    SELECT
      AVG(ctr2.ctr_total_return) * 1.2 AS _col_0
    FROM customer_total_return AS ctr2
    WHERE
      ctr1.ctr_state = ctr2.ctr_state
  )
  AND customer_address.ca_address_sk = customer.c_current_addr_sk
  AND customer_address.ca_state = 'GA'
  AND ctr1.ctr_customer_sk = customer.c_customer_sk
ORDER BY
  c_customer_id NULLS FIRST,
  c_salutation NULLS FIRST,
  c_first_name NULLS FIRST,
  c_last_name NULLS FIRST,
  c_preferred_cust_flag NULLS FIRST,
  c_birth_day NULLS FIRST,
  c_birth_month NULLS FIRST,
  c_birth_year NULLS FIRST,
  c_birth_country NULLS FIRST,
  c_login NULLS FIRST,
  c_email_address NULLS FIRST,
  c_last_review_date_sk NULLS FIRST,
  ctr_total_return NULLS FIRST
LIMIT 100;
