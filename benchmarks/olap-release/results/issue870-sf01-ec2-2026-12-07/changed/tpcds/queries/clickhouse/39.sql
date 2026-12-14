WITH inv AS (
  SELECT
    foo.w_warehouse_name AS w_warehouse_name,
    foo.w_warehouse_sk AS w_warehouse_sk,
    foo.i_item_sk AS i_item_sk,
    foo.d_moy AS d_moy,
    foo.stdev AS stdev,
    foo.mean AS mean,
    CASE foo.mean
      WHEN 0
      THEN NULL
      ELSE CAST(foo.stdev AS Nullable(Float64)) / foo.mean
    END AS cov
  FROM (
    SELECT
      warehouse.w_warehouse_name AS w_warehouse_name,
      warehouse.w_warehouse_sk AS w_warehouse_sk,
      item.i_item_sk AS i_item_sk,
      date_dim.d_moy AS d_moy,
      CASE
        WHEN COUNT(inventory.inv_quantity_on_hand) > 1
        THEN STDDEV_SAMP(inventory.inv_quantity_on_hand)
        ELSE NULL
      END * 1.000 AS stdev,
      AVG(inventory.inv_quantity_on_hand) AS mean
    FROM inventory AS inventory, item AS item, warehouse AS warehouse, date_dim AS date_dim
    WHERE
      inventory.inv_item_sk = item.i_item_sk
      AND inventory.inv_warehouse_sk = warehouse.w_warehouse_sk
      AND inventory.inv_date_sk = date_dim.d_date_sk
      AND date_dim.d_year = 2001
    GROUP BY
      warehouse.w_warehouse_name,
      warehouse.w_warehouse_sk,
      item.i_item_sk,
      date_dim.d_moy
  ) AS foo
  WHERE
    CASE foo.mean WHEN 0 THEN 0 ELSE CAST(foo.stdev AS Nullable(Float64)) / foo.mean END > 1
)
SELECT
  inv1.w_warehouse_sk AS wsk1,
  inv1.i_item_sk AS isk1,
  inv1.d_moy AS dmoy1,
  inv1.mean AS mean1,
  inv1.cov AS cov1,
  inv2.w_warehouse_sk AS w_warehouse_sk,
  inv2.i_item_sk AS i_item_sk,
  inv2.d_moy AS d_moy,
  inv2.mean AS mean,
  inv2.cov AS cov
FROM inv AS inv1, inv AS inv2
WHERE
  inv1.i_item_sk = inv2.i_item_sk
  AND inv1.w_warehouse_sk = inv2.w_warehouse_sk
  AND inv1.d_moy = 1
  AND inv2.d_moy = 1 + 1
ORDER BY
  inv1.w_warehouse_sk NULLS FIRST,
  inv1.i_item_sk NULLS FIRST,
  inv1.d_moy NULLS FIRST,
  inv1.mean NULLS FIRST,
  inv1.cov NULLS FIRST,
  inv2.d_moy NULLS FIRST,
  inv2.mean NULLS FIRST,
  inv2.cov NULLS FIRST;
