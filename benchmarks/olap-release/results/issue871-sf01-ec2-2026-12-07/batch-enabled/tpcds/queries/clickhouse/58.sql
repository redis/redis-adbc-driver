WITH ss_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(store_sales.ss_ext_sales_price) AS ss_item_rev
  FROM store_sales AS store_sales, item AS item, date_dim AS date_dim
  WHERE
    store_sales.ss_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq = (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date = '2000-01-03'
        )
    )
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
), cs_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(catalog_sales.cs_ext_sales_price) AS cs_item_rev
  FROM catalog_sales AS catalog_sales, item AS item, date_dim AS date_dim
  WHERE
    catalog_sales.cs_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq = (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date = '2000-01-03'
        )
    )
    AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
), ws_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(web_sales.ws_ext_sales_price) AS ws_item_rev
  FROM web_sales AS web_sales, item AS item, date_dim AS date_dim
  WHERE
    web_sales.ws_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq = (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date = '2000-01-03'
        )
    )
    AND web_sales.ws_sold_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
)
SELECT
  ss_items.item_id AS item_id,
  ss_items.ss_item_rev AS ss_item_rev,
  CAST(ss_items.ss_item_rev AS Nullable(Float64)) / (
    CAST((
      ss_items.ss_item_rev + cs_items.cs_item_rev + ws_items.ws_item_rev
    ) AS Nullable(Float64)) / 3
  ) * 100 AS ss_dev,
  cs_items.cs_item_rev AS cs_item_rev,
  CAST(cs_items.cs_item_rev AS Nullable(Float64)) / (
    CAST((
      ss_items.ss_item_rev + cs_items.cs_item_rev + ws_items.ws_item_rev
    ) AS Nullable(Float64)) / 3
  ) * 100 AS cs_dev,
  ws_items.ws_item_rev AS ws_item_rev,
  CAST(ws_items.ws_item_rev AS Nullable(Float64)) / (
    CAST((
      ss_items.ss_item_rev + cs_items.cs_item_rev + ws_items.ws_item_rev
    ) AS Nullable(Float64)) / 3
  ) * 100 AS ws_dev,
  CAST((
    ss_items.ss_item_rev + cs_items.cs_item_rev + ws_items.ws_item_rev
  ) AS Nullable(Float64)) / 3 AS average
FROM ss_items AS ss_items, cs_items AS cs_items, ws_items AS ws_items
WHERE
  ss_items.item_id = cs_items.item_id
  AND ss_items.item_id = ws_items.item_id
  AND ss_items.ss_item_rev BETWEEN 0.9 * cs_items.cs_item_rev AND 1.1 * cs_items.cs_item_rev
  AND ss_items.ss_item_rev BETWEEN 0.9 * ws_items.ws_item_rev AND 1.1 * ws_items.ws_item_rev
  AND cs_items.cs_item_rev BETWEEN 0.9 * ss_items.ss_item_rev AND 1.1 * ss_items.ss_item_rev
  AND cs_items.cs_item_rev BETWEEN 0.9 * ws_items.ws_item_rev AND 1.1 * ws_items.ws_item_rev
  AND ws_items.ws_item_rev BETWEEN 0.9 * ss_items.ss_item_rev AND 1.1 * ss_items.ss_item_rev
  AND ws_items.ws_item_rev BETWEEN 0.9 * cs_items.cs_item_rev AND 1.1 * cs_items.cs_item_rev
ORDER BY
  ss_items.item_id NULLS FIRST,
  ss_item_rev NULLS FIRST
LIMIT 100;
