SELECT
  SUM(web_sales.ws_ext_discount_amt) AS "excess discount amount"
FROM web_sales AS web_sales, item AS item, date_dim AS date_dim
WHERE
  item.i_manufact_id = 350
  AND item.i_item_sk = web_sales.ws_item_sk
  AND date_dim.d_date BETWEEN '2000-01-27' AND CAST('2000-04-26' AS Nullable(DATE))
  AND date_dim.d_date_sk = web_sales.ws_sold_date_sk
  AND web_sales.ws_ext_discount_amt > (
    SELECT
      1.3 * AVG(web_sales.ws_ext_discount_amt) AS _col_0
    FROM web_sales AS web_sales, date_dim AS date_dim
    WHERE
      web_sales.ws_item_sk = item.i_item_sk
      AND date_dim.d_date BETWEEN '2000-01-27' AND CAST('2000-04-26' AS Nullable(DATE))
      AND date_dim.d_date_sk = web_sales.ws_sold_date_sk
  )
ORDER BY
  SUM(web_sales.ws_ext_discount_amt)
LIMIT 100;
