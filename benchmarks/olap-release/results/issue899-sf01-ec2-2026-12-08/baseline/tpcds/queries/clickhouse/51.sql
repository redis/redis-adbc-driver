WITH web_v1 AS (
  SELECT
    web_sales.ws_item_sk AS item_sk,
    date_dim.d_date AS d_date,
    SUM(SUM(web_sales.ws_sales_price)) OVER (
      PARTITION BY web_sales.ws_item_sk
      ORDER BY date_dim.d_date
      ROWS BETWEEN UNBOUNDED preceding AND CURRENT ROW
    ) AS cume_sales
  FROM web_sales AS web_sales, date_dim AS date_dim
  WHERE
    web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
    AND NOT (
      web_sales.ws_item_sk IS NULL
    )
  GROUP BY
    web_sales.ws_item_sk,
    date_dim.d_date
), store_v1 AS (
  SELECT
    store_sales.ss_item_sk AS item_sk,
    date_dim.d_date AS d_date,
    SUM(SUM(store_sales.ss_sales_price)) OVER (
      PARTITION BY store_sales.ss_item_sk
      ORDER BY date_dim.d_date
      ROWS BETWEEN UNBOUNDED preceding AND CURRENT ROW
    ) AS cume_sales
  FROM store_sales AS store_sales, date_dim AS date_dim
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
    AND NOT (
      store_sales.ss_item_sk IS NULL
    )
  GROUP BY
    store_sales.ss_item_sk,
    date_dim.d_date
)
SELECT
  y.item_sk AS item_sk,
  y.d_date AS d_date,
  y.web_sales AS web_sales,
  y.store_sales AS store_sales,
  y.web_cumulative AS web_cumulative,
  y.store_cumulative AS store_cumulative
FROM (
  SELECT
    x.item_sk AS item_sk,
    x.d_date AS d_date,
    x.web_sales AS web_sales,
    x.store_sales AS store_sales,
    MAX(x.web_sales) OVER (
      PARTITION BY x.item_sk
      ORDER BY x.d_date
      ROWS BETWEEN UNBOUNDED preceding AND CURRENT ROW
    ) AS web_cumulative,
    MAX(x.store_sales) OVER (
      PARTITION BY x.item_sk
      ORDER BY x.d_date
      ROWS BETWEEN UNBOUNDED preceding AND CURRENT ROW
    ) AS store_cumulative
  FROM (
    SELECT
      CASE WHEN NOT (
        web.item_sk IS NULL
      ) THEN web.item_sk ELSE store.item_sk END AS item_sk,
      CASE WHEN NOT (
        web.d_date IS NULL
      ) THEN web.d_date ELSE store.d_date END AS d_date,
      web.cume_sales AS web_sales,
      store.cume_sales AS store_sales
    FROM web_v1 AS web
    FULL OUTER JOIN store_v1 AS store
      ON (
        web.item_sk = store.item_sk AND web.d_date = store.d_date
      )
  ) AS x
) AS y
WHERE
  y.web_cumulative > y.store_cumulative
ORDER BY
  y.item_sk NULLS FIRST,
  y.d_date NULLS FIRST
LIMIT 100;
