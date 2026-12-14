SELECT
  SUM(store_sales.ss_net_profit) AS total_sum,
  store.s_state AS s_state,
  store.s_county AS s_county,
  GROUPING(store.s_state) + GROUPING(store.s_county) AS lochierarchy,
  RANK() OVER (
    PARTITION BY GROUPING(store.s_state) + GROUPING(store.s_county), CASE WHEN GROUPING(store.s_county) = 0 THEN store.s_state END
    ORDER BY SUM(store_sales.ss_net_profit) DESC
  ) AS rank_within_parent
FROM store_sales AS store_sales, date_dim AS d1, store AS store
WHERE
  d1.d_month_seq BETWEEN 1200 AND 1200 + 11
  AND d1.d_date_sk = store_sales.ss_sold_date_sk
  AND store.s_store_sk = store_sales.ss_store_sk
  AND store.s_state IN (
    SELECT
      tmp1.s_state AS s_state
    FROM (
      SELECT
        store.s_state AS s_state,
        RANK() OVER (PARTITION BY store.s_state ORDER BY SUM(store_sales.ss_net_profit) DESC) AS ranking
      FROM store_sales AS store_sales, store AS store, date_dim AS date_dim
      WHERE
        date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
        AND date_dim.d_date_sk = store_sales.ss_sold_date_sk
        AND store.s_store_sk = store_sales.ss_store_sk
      GROUP BY
        store.s_state
    ) AS tmp1
    WHERE
      tmp1.ranking <= 5
  )
GROUP BY
  ROLLUP (
    store.s_state,
    store.s_county
  )
ORDER BY
  lochierarchy DESC,
  CASE
    WHEN GROUPING(store.s_state) + GROUPING(store.s_county) = 0
    THEN store.s_state
  END,
  rank_within_parent
LIMIT 100;
