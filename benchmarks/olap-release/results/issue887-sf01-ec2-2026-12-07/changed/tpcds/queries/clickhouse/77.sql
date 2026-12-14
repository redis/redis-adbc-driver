WITH ss AS (
  SELECT
    store.s_store_sk AS s_store_sk,
    SUM(store_sales.ss_ext_sales_price) AS sales,
    SUM(store_sales.ss_net_profit) AS profit
  FROM store_sales AS store_sales, date_dim AS date_dim, store AS store
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND store_sales.ss_store_sk = store.s_store_sk
  GROUP BY
    store.s_store_sk
), sr AS (
  SELECT
    store.s_store_sk AS s_store_sk,
    SUM(store_returns.sr_return_amt) AS returns_,
    SUM(store_returns.sr_net_loss) AS profit_loss
  FROM store_returns AS store_returns, date_dim AS date_dim, store AS store
  WHERE
    store_returns.sr_returned_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND store_returns.sr_store_sk = store.s_store_sk
  GROUP BY
    store.s_store_sk
), cs AS (
  SELECT
    catalog_sales.cs_call_center_sk AS cs_call_center_sk,
    SUM(catalog_sales.cs_ext_sales_price) AS sales,
    SUM(catalog_sales.cs_net_profit) AS profit
  FROM catalog_sales AS catalog_sales, date_dim AS date_dim
  WHERE
    catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
  GROUP BY
    catalog_sales.cs_call_center_sk
), cr AS (
  SELECT
    catalog_returns.cr_call_center_sk AS cr_call_center_sk,
    SUM(catalog_returns.cr_return_amount) AS returns_,
    SUM(catalog_returns.cr_net_loss) AS profit_loss
  FROM catalog_returns AS catalog_returns, date_dim AS date_dim
  WHERE
    catalog_returns.cr_returned_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
  GROUP BY
    catalog_returns.cr_call_center_sk
), ws AS (
  SELECT
    web_page.wp_web_page_sk AS wp_web_page_sk,
    SUM(web_sales.ws_ext_sales_price) AS sales,
    SUM(web_sales.ws_net_profit) AS profit
  FROM web_sales AS web_sales, date_dim AS date_dim, web_page AS web_page
  WHERE
    web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND web_sales.ws_web_page_sk = web_page.wp_web_page_sk
  GROUP BY
    web_page.wp_web_page_sk
), wr AS (
  SELECT
    web_page.wp_web_page_sk AS wp_web_page_sk,
    SUM(web_returns.wr_return_amt) AS returns_,
    SUM(web_returns.wr_net_loss) AS profit_loss
  FROM web_returns AS web_returns, date_dim AS date_dim, web_page AS web_page
  WHERE
    web_returns.wr_returned_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND web_returns.wr_web_page_sk = web_page.wp_web_page_sk
  GROUP BY
    web_page.wp_web_page_sk
)
SELECT
  x.channel AS channel,
  x.id AS id,
  SUM(x.sales) AS sales,
  SUM(x.returns_) AS returns_,
  SUM(x.profit) AS profit
FROM (
  SELECT
    'store channel' AS channel,
    ss.s_store_sk AS id,
    ss.sales AS sales,
    COALESCE(sr.returns_, 0) AS returns_,
    (
      ss.profit - COALESCE(sr.profit_loss, 0)
    ) AS profit
  FROM ss AS ss
  LEFT JOIN sr AS sr
    ON ss.s_store_sk = sr.s_store_sk
  UNION ALL
  SELECT
    'catalog channel' AS channel,
    cs.cs_call_center_sk AS id,
    cs.sales AS sales,
    cr.returns_ AS returns_,
    (
      cs.profit - cr.profit_loss
    ) AS profit
  FROM cs AS cs, cr AS cr
  UNION ALL
  SELECT
    'web channel' AS channel,
    ws.wp_web_page_sk AS id,
    ws.sales AS sales,
    COALESCE(wr.returns_, 0) AS returns_,
    (
      ws.profit - COALESCE(wr.profit_loss, 0)
    ) AS profit
  FROM ws AS ws
  LEFT JOIN wr AS wr
    ON ws.wp_web_page_sk = wr.wp_web_page_sk
) AS x
GROUP BY
  ROLLUP (
    x.channel,
    x.id
  )
ORDER BY
  channel NULLS FIRST,
  id NULLS FIRST,
  returns_ DESC
LIMIT 100;
