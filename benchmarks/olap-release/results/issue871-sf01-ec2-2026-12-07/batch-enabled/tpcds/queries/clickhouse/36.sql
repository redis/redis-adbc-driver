WITH results AS (
  SELECT
    SUM(store_sales.ss_net_profit) AS ss_net_profit,
    SUM(store_sales.ss_ext_sales_price) AS ss_ext_sales_price,
    CAST((
      SUM(store_sales.ss_net_profit) * 1.0000
    ) AS Nullable(Float64)) / SUM(store_sales.ss_ext_sales_price) AS gross_margin,
    item.i_category AS i_category,
    item.i_class AS i_class,
    0 AS g_category,
    0 AS g_class
  FROM store_sales AS store_sales, date_dim AS d1, item AS item, store AS store
  WHERE
    d1.d_year = 2001
    AND d1.d_date_sk = store_sales.ss_sold_date_sk
    AND item.i_item_sk = store_sales.ss_item_sk
    AND store.s_store_sk = store_sales.ss_store_sk
    AND store.s_state = 'TN'
  GROUP BY
    item.i_category,
    item.i_class
), results_rollup AS (
  SELECT
    results.gross_margin AS gross_margin,
    results.i_category AS i_category,
    results.i_class AS i_class,
    0 AS t_category,
    0 AS t_class,
    0 AS lochierarchy
  FROM results AS results
  UNION DISTINCT
  SELECT
    CAST((
      SUM(results.ss_net_profit) * 1.0000
    ) AS Nullable(Float64)) / SUM(results.ss_ext_sales_price) AS gross_margin,
    results.i_category AS i_category,
    NULL AS i_class,
    0 AS t_category,
    1 AS t_class,
    1 AS lochierarchy
  FROM results AS results
  GROUP BY
    results.i_category
  UNION DISTINCT
  SELECT
    CAST((
      SUM(results.ss_net_profit) * 1.0000
    ) AS Nullable(Float64)) / SUM(results.ss_ext_sales_price) AS gross_margin,
    NULL AS i_category,
    NULL AS i_class,
    1 AS t_category,
    1 AS t_class,
    2 AS lochierarchy
  FROM results AS results
)
SELECT
  results_rollup.gross_margin AS gross_margin,
  results_rollup.i_category AS i_category,
  results_rollup.i_class AS i_class,
  results_rollup.lochierarchy AS lochierarchy,
  RANK() OVER (
    PARTITION BY results_rollup.lochierarchy, CASE WHEN results_rollup.t_class = 0 THEN results_rollup.i_category END
    ORDER BY results_rollup.gross_margin ASC
  ) AS rank_within_parent
FROM results_rollup AS results_rollup
ORDER BY
  lochierarchy DESC NULLS FIRST,
  CASE WHEN results_rollup.lochierarchy = 0 THEN results_rollup.i_category END NULLS FIRST,
  rank_within_parent NULLS FIRST
LIMIT 100;
