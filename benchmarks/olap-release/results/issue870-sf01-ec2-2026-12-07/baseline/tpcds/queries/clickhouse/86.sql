SELECT
  SUM(web_sales.ws_net_paid) AS total_sum,
  item.i_category AS i_category,
  item.i_class AS i_class,
  GROUPING(item.i_category) + GROUPING(item.i_class) AS lochierarchy,
  RANK() OVER (
    PARTITION BY GROUPING(item.i_category) + GROUPING(item.i_class), CASE WHEN GROUPING(item.i_class) = 0 THEN item.i_category END
    ORDER BY SUM(web_sales.ws_net_paid) DESC
  ) AS rank_within_parent
FROM web_sales AS web_sales, date_dim AS d1, item AS item
WHERE
  d1.d_month_seq BETWEEN 1200 AND 1200 + 11
  AND d1.d_date_sk = web_sales.ws_sold_date_sk
  AND item.i_item_sk = web_sales.ws_item_sk
GROUP BY
  ROLLUP (
    item.i_category,
    item.i_class
  )
ORDER BY
  lochierarchy DESC NULLS FIRST,
  CASE
    WHEN GROUPING(item.i_category) + GROUPING(item.i_class) = 0
    THEN item.i_category
  END NULLS FIRST,
  rank_within_parent NULLS FIRST
LIMIT 100;
