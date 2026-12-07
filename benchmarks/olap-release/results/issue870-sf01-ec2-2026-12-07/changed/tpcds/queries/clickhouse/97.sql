WITH ssci AS (
  SELECT
    store_sales.ss_customer_sk AS customer_sk,
    store_sales.ss_item_sk AS item_sk
  FROM store_sales AS store_sales, date_dim AS date_dim
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  GROUP BY
    store_sales.ss_customer_sk,
    store_sales.ss_item_sk
), csci AS (
  SELECT
    catalog_sales.cs_bill_customer_sk AS customer_sk,
    catalog_sales.cs_item_sk AS item_sk
  FROM catalog_sales AS catalog_sales, date_dim AS date_dim
  WHERE
    catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
  GROUP BY
    catalog_sales.cs_bill_customer_sk,
    catalog_sales.cs_item_sk
)
SELECT
  SUM(
    CASE
      WHEN NOT (
        ssci.customer_sk IS NULL
      ) AND csci.customer_sk IS NULL
      THEN 1
      ELSE 0
    END
  ) AS store_only,
  SUM(
    CASE
      WHEN ssci.customer_sk IS NULL AND NOT (
        csci.customer_sk IS NULL
      )
      THEN 1
      ELSE 0
    END
  ) AS catalog_only,
  SUM(
    CASE
      WHEN NOT (
        ssci.customer_sk IS NULL
      ) AND NOT (
        csci.customer_sk IS NULL
      )
      THEN 1
      ELSE 0
    END
  ) AS store_and_catalog
FROM ssci AS ssci
FULL OUTER JOIN csci AS csci
  ON (
    ssci.customer_sk = csci.customer_sk AND ssci.item_sk = csci.item_sk
  )
LIMIT 100;
