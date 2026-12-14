SELECT
  t.ss_customer_sk AS ss_customer_sk,
  SUM(t.act_sales) AS sumsales
FROM (
  SELECT
    store_sales.ss_item_sk AS ss_item_sk,
    store_sales.ss_ticket_number AS ss_ticket_number,
    store_sales.ss_customer_sk AS ss_customer_sk,
    CASE
      WHEN NOT (
        store_returns.sr_return_quantity IS NULL
      )
      THEN (
        store_sales.ss_quantity - store_returns.sr_return_quantity
      ) * store_sales.ss_sales_price
      ELSE (
        store_sales.ss_quantity * store_sales.ss_sales_price
      )
    END AS act_sales
  FROM store_sales AS store_sales
  LEFT OUTER JOIN store_returns AS store_returns
    ON (
      store_returns.sr_item_sk = store_sales.ss_item_sk
      AND store_returns.sr_ticket_number = store_sales.ss_ticket_number
    ), reason AS reason
  WHERE
    store_returns.sr_reason_sk = reason.r_reason_sk
    AND reason.r_reason_desc = 'reason 28'
) AS t
GROUP BY
  t.ss_customer_sk
ORDER BY
  sumsales NULLS FIRST,
  ss_customer_sk NULLS FIRST
LIMIT 100;
