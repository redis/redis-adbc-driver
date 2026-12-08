SELECT
  item.i_item_id AS i_item_id,
  item.i_item_desc AS i_item_desc,
  item.i_current_price AS i_current_price
FROM item AS item, inventory AS inventory, date_dim AS date_dim, store_sales AS store_sales
WHERE
  item.i_current_price BETWEEN 62 AND 62 + 30
  AND inventory.inv_item_sk = item.i_item_sk
  AND date_dim.d_date_sk = inventory.inv_date_sk
  AND date_dim.d_date BETWEEN CAST('2000-05-25' AS Nullable(DATE)) AND CAST('2000-07-24' AS Nullable(DATE))
  AND item.i_manufact_id IN (129, 270, 821, 423)
  AND inventory.inv_quantity_on_hand BETWEEN 100 AND 500
  AND store_sales.ss_item_sk = item.i_item_sk
GROUP BY
  item.i_item_id,
  item.i_item_desc,
  item.i_current_price
ORDER BY
  i_item_id
LIMIT 100;
