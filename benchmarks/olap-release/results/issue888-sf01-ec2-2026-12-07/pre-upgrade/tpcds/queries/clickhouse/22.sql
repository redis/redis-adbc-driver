SELECT
  item.i_product_name AS i_product_name,
  item.i_brand AS i_brand,
  item.i_class AS i_class,
  item.i_category AS i_category,
  AVG(inventory.inv_quantity_on_hand) AS qoh
FROM inventory AS inventory, date_dim AS date_dim, item AS item
WHERE
  inventory.inv_date_sk = date_dim.d_date_sk
  AND inventory.inv_item_sk = item.i_item_sk
  AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
GROUP BY
  ROLLUP (
    item.i_product_name,
    item.i_brand,
    item.i_class,
    item.i_category
  )
ORDER BY
  qoh NULLS FIRST,
  i_product_name NULLS FIRST,
  i_brand NULLS FIRST,
  i_class NULLS FIRST,
  i_category NULLS FIRST
LIMIT 100;
