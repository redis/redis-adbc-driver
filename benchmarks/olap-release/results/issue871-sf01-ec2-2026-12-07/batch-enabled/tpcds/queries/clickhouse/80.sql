WITH ssr AS (
  SELECT
    store.s_store_id AS store_id,
    SUM(store_sales.ss_ext_sales_price) AS sales,
    SUM(COALESCE(store_returns.sr_return_amt, 0)) AS returns_,
    SUM(store_sales.ss_net_profit - COALESCE(store_returns.sr_net_loss, 0)) AS profit
  FROM store_sales AS store_sales
  LEFT OUTER JOIN store_returns AS store_returns
    ON (
      store_sales.ss_item_sk = store_returns.sr_item_sk
      AND store_sales.ss_ticket_number = store_returns.sr_ticket_number
    ), date_dim AS date_dim, store AS store, item AS item, promotion AS promotion
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_item_sk = item.i_item_sk
    AND item.i_current_price > 50
    AND store_sales.ss_promo_sk = promotion.p_promo_sk
    AND promotion.p_channel_tv = 'N'
  GROUP BY
    store.s_store_id
), csr AS (
  SELECT
    catalog_page.cp_catalog_page_id AS catalog_page_id,
    SUM(catalog_sales.cs_ext_sales_price) AS sales,
    SUM(COALESCE(catalog_returns.cr_return_amount, 0)) AS returns_,
    SUM(catalog_sales.cs_net_profit - COALESCE(catalog_returns.cr_net_loss, 0)) AS profit
  FROM catalog_sales AS catalog_sales
  LEFT OUTER JOIN catalog_returns AS catalog_returns
    ON (
      catalog_sales.cs_item_sk = catalog_returns.cr_item_sk
      AND catalog_sales.cs_order_number = catalog_returns.cr_order_number
    ), date_dim AS date_dim, catalog_page AS catalog_page, item AS item, promotion AS promotion
  WHERE
    catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND catalog_sales.cs_catalog_page_sk = catalog_page.cp_catalog_page_sk
    AND catalog_sales.cs_item_sk = item.i_item_sk
    AND item.i_current_price > 50
    AND catalog_sales.cs_promo_sk = promotion.p_promo_sk
    AND promotion.p_channel_tv = 'N'
  GROUP BY
    catalog_page.cp_catalog_page_id
), wsr AS (
  SELECT
    web_site.web_site_id AS web_site_id,
    SUM(web_sales.ws_ext_sales_price) AS sales,
    SUM(COALESCE(web_returns.wr_return_amt, 0)) AS returns_,
    SUM(web_sales.ws_net_profit - COALESCE(web_returns.wr_net_loss, 0)) AS profit
  FROM web_sales AS web_sales
  LEFT OUTER JOIN web_returns AS web_returns
    ON (
      web_sales.ws_item_sk = web_returns.wr_item_sk
      AND web_sales.ws_order_number = web_returns.wr_order_number
    ), date_dim AS date_dim, web_site AS web_site, item AS item, promotion AS promotion
  WHERE
    web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-08-23' AS Nullable(DATE)) AND CAST('2000-09-22' AS Nullable(DATE))
    AND web_sales.ws_web_site_sk = web_site.web_site_sk
    AND web_sales.ws_item_sk = item.i_item_sk
    AND item.i_current_price > 50
    AND web_sales.ws_promo_sk = promotion.p_promo_sk
    AND promotion.p_channel_tv = 'N'
  GROUP BY
    web_site.web_site_id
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
    CONCAT('store', COALESCE(ssr.store_id, '')) AS id,
    ssr.sales AS sales,
    ssr.returns_ AS returns_,
    ssr.profit AS profit
  FROM ssr AS ssr
  UNION ALL
  SELECT
    'catalog channel' AS channel,
    CONCAT('catalog_page', COALESCE(csr.catalog_page_id, '')) AS id,
    csr.sales AS sales,
    csr.returns_ AS returns_,
    csr.profit AS profit
  FROM csr AS csr
  UNION ALL
  SELECT
    'web channel' AS channel,
    CONCAT('web_site', COALESCE(wsr.web_site_id, '')) AS id,
    wsr.sales AS sales,
    wsr.returns_ AS returns_,
    wsr.profit AS profit
  FROM wsr AS wsr
) AS x
GROUP BY
  ROLLUP (
    x.channel,
    x.id
  )
ORDER BY
  channel NULLS FIRST,
  id NULLS FIRST
LIMIT 100;
