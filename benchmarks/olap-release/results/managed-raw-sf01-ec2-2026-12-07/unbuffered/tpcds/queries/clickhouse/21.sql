SELECT
  x.w_warehouse_name AS w_warehouse_name,
  x.i_item_id AS i_item_id,
  x.inv_before AS inv_before,
  x.inv_after AS inv_after
FROM (
  SELECT
    warehouse.w_warehouse_name AS w_warehouse_name,
    item.i_item_id AS i_item_id,
    SUM(
      CASE
        WHEN (
          CAST(date_dim.d_date AS Nullable(DATE)) < CAST('2000-03-11' AS Nullable(DATE))
        )
        THEN inventory.inv_quantity_on_hand
        ELSE 0
      END
    ) AS inv_before,
    SUM(
      CASE
        WHEN (
          CAST(date_dim.d_date AS Nullable(DATE)) >= CAST('2000-03-11' AS Nullable(DATE))
        )
        THEN inventory.inv_quantity_on_hand
        ELSE 0
      END
    ) AS inv_after
  FROM inventory AS inventory, warehouse AS warehouse, item AS item, date_dim AS date_dim
  WHERE
    item.i_current_price BETWEEN 0.99 AND 1.49
    AND item.i_item_sk = inventory.inv_item_sk
    AND inventory.inv_warehouse_sk = warehouse.w_warehouse_sk
    AND inventory.inv_date_sk = date_dim.d_date_sk
    AND date_dim.d_date BETWEEN CAST('2000-02-10' AS Nullable(DATE)) AND CAST('2000-04-10' AS Nullable(DATE))
  GROUP BY
    warehouse.w_warehouse_name,
    item.i_item_id
) AS x
WHERE
  (
    CASE
      WHEN x.inv_before > 0
      THEN CAST((
        x.inv_after * 1.000
      ) AS Nullable(Float64)) / x.inv_before
      ELSE NULL
    END
  ) BETWEEN CAST(2.000 AS Nullable(Float64)) / 3.000 AND CAST(3.000 AS Nullable(Float64)) / 2.000
ORDER BY
  x.w_warehouse_name NULLS FIRST,
  x.i_item_id NULLS FIRST
LIMIT 100;
