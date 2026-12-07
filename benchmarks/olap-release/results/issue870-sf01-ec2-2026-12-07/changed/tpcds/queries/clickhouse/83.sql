WITH sr_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(store_returns.sr_return_quantity) AS sr_item_qty
  FROM store_returns AS store_returns, item AS item, date_dim AS date_dim
  WHERE
    store_returns.sr_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq IN (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date IN ('2000-06-30', '2000-09-27', '2000-11-17')
        )
    )
    AND store_returns.sr_returned_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
), cr_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(catalog_returns.cr_return_quantity) AS cr_item_qty
  FROM catalog_returns AS catalog_returns, item AS item, date_dim AS date_dim
  WHERE
    catalog_returns.cr_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq IN (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date IN ('2000-06-30', '2000-09-27', '2000-11-17')
        )
    )
    AND catalog_returns.cr_returned_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
), wr_items AS (
  SELECT
    item.i_item_id AS item_id,
    SUM(web_returns.wr_return_quantity) AS wr_item_qty
  FROM web_returns AS web_returns, item AS item, date_dim AS date_dim
  WHERE
    web_returns.wr_item_sk = item.i_item_sk
    AND date_dim.d_date IN (
      SELECT
        date_dim.d_date AS d_date
      FROM date_dim AS date_dim
      WHERE
        date_dim.d_week_seq IN (
          SELECT
            date_dim.d_week_seq AS d_week_seq
          FROM date_dim AS date_dim
          WHERE
            date_dim.d_date IN ('2000-06-30', '2000-09-27', '2000-11-17')
        )
    )
    AND web_returns.wr_returned_date_sk = date_dim.d_date_sk
  GROUP BY
    item.i_item_id
)
SELECT
  sr_items.item_id AS item_id,
  sr_items.sr_item_qty AS sr_item_qty,
  CAST(CAST((
    sr_items.sr_item_qty * 1.0000
  ) AS Nullable(Float64)) / (
    sr_items.sr_item_qty + cr_items.cr_item_qty + wr_items.wr_item_qty
  ) AS Nullable(Float64)) / 3.0000 * 100 AS sr_dev,
  cr_items.cr_item_qty AS cr_item_qty,
  CAST(CAST((
    cr_items.cr_item_qty * 1.0000
  ) AS Nullable(Float64)) / (
    sr_items.sr_item_qty + cr_items.cr_item_qty + wr_items.wr_item_qty
  ) AS Nullable(Float64)) / 3.0000 * 100 AS cr_dev,
  wr_items.wr_item_qty AS wr_item_qty,
  CAST(CAST((
    wr_items.wr_item_qty * 1.0000
  ) AS Nullable(Float64)) / (
    sr_items.sr_item_qty + cr_items.cr_item_qty + wr_items.wr_item_qty
  ) AS Nullable(Float64)) / 3.0000 * 100 AS wr_dev,
  CAST((
    sr_items.sr_item_qty + cr_items.cr_item_qty + wr_items.wr_item_qty
  ) AS Nullable(Float64)) / 3.0 AS average
FROM sr_items AS sr_items, cr_items AS cr_items, wr_items AS wr_items
WHERE
  sr_items.item_id = cr_items.item_id AND sr_items.item_id = wr_items.item_id
ORDER BY
  sr_items.item_id NULLS FIRST,
  sr_item_qty NULLS FIRST
LIMIT 100;
