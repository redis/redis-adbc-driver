SELECT
  asceding.rnk AS rnk,
  i1.i_product_name AS best_performing,
  i2.i_product_name AS worst_performing
FROM (
  SELECT
    v11.item_sk AS item_sk,
    v11.rnk AS rnk
  FROM (
    SELECT
      v1.item_sk AS item_sk,
      RANK() OVER (ORDER BY v1.rank_col ASC) AS rnk
    FROM (
      SELECT
        ss1.ss_item_sk AS item_sk,
        AVG(ss1.ss_net_profit) AS rank_col
      FROM store_sales AS ss1
      WHERE
        ss1.ss_store_sk = 4
      GROUP BY
        ss1.ss_item_sk
      HAVING
        AVG(ss1.ss_net_profit) > 0.9 * (
          SELECT
            AVG(store_sales.ss_net_profit) AS rank_col
          FROM store_sales AS store_sales
          WHERE
            store_sales.ss_store_sk = 4 AND store_sales.ss_addr_sk IS NULL
          GROUP BY
            store_sales.ss_store_sk
        )
    ) AS v1
  ) AS v11
  WHERE
    v11.rnk < 11
) AS asceding, (
  SELECT
    v21.item_sk AS item_sk,
    v21.rnk AS rnk
  FROM (
    SELECT
      v2.item_sk AS item_sk,
      RANK() OVER (ORDER BY v2.rank_col DESC) AS rnk
    FROM (
      SELECT
        ss1.ss_item_sk AS item_sk,
        AVG(ss1.ss_net_profit) AS rank_col
      FROM store_sales AS ss1
      WHERE
        ss1.ss_store_sk = 4
      GROUP BY
        ss1.ss_item_sk
      HAVING
        AVG(ss1.ss_net_profit) > 0.9 * (
          SELECT
            AVG(store_sales.ss_net_profit) AS rank_col
          FROM store_sales AS store_sales
          WHERE
            store_sales.ss_store_sk = 4 AND store_sales.ss_addr_sk IS NULL
          GROUP BY
            store_sales.ss_store_sk
        )
    ) AS v2
  ) AS v21
  WHERE
    v21.rnk < 11
) AS descending, item AS i1, item AS i2
WHERE
  asceding.rnk = descending.rnk
  AND i1.i_item_sk = asceding.item_sk
  AND i2.i_item_sk = descending.item_sk
ORDER BY
  asceding.rnk,
  i1.i_product_name DESC,
  i2.i_product_name DESC
LIMIT 100;
