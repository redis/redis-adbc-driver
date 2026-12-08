SELECT
  dw2.i_category AS i_category,
  dw2.i_class AS i_class,
  dw2.i_brand AS i_brand,
  dw2.i_product_name AS i_product_name,
  dw2.d_year AS d_year,
  dw2.d_qoy AS d_qoy,
  dw2.d_moy AS d_moy,
  dw2.s_store_id AS s_store_id,
  dw2.sumsales AS sumsales,
  dw2.rk AS rk
FROM (
  SELECT
    dw1.i_category AS i_category,
    dw1.i_class AS i_class,
    dw1.i_brand AS i_brand,
    dw1.i_product_name AS i_product_name,
    dw1.d_year AS d_year,
    dw1.d_qoy AS d_qoy,
    dw1.d_moy AS d_moy,
    dw1.s_store_id AS s_store_id,
    dw1.sumsales AS sumsales,
    RANK() OVER (PARTITION BY dw1.i_category ORDER BY dw1.sumsales DESC) AS rk
  FROM (
    SELECT
      item.i_category AS i_category,
      item.i_class AS i_class,
      item.i_brand AS i_brand,
      item.i_product_name AS i_product_name,
      date_dim.d_year AS d_year,
      date_dim.d_qoy AS d_qoy,
      date_dim.d_moy AS d_moy,
      store.s_store_id AS s_store_id,
      SUM(COALESCE(store_sales.ss_sales_price * store_sales.ss_quantity, 0)) AS sumsales
    FROM store_sales AS store_sales, date_dim AS date_dim, store AS store, item AS item
    WHERE
      store_sales.ss_sold_date_sk = date_dim.d_date_sk
      AND store_sales.ss_item_sk = item.i_item_sk
      AND store_sales.ss_store_sk = store.s_store_sk
      AND date_dim.d_month_seq BETWEEN 1200 AND 1200 + 11
    GROUP BY
      ROLLUP (
        item.i_category,
        item.i_class,
        item.i_brand,
        item.i_product_name,
        date_dim.d_year,
        date_dim.d_qoy,
        date_dim.d_moy,
        store.s_store_id
      )
  ) AS dw1
) AS dw2
WHERE
  dw2.rk <= 100
ORDER BY
  dw2.i_category NULLS FIRST,
  dw2.i_class NULLS FIRST,
  dw2.i_brand NULLS FIRST,
  dw2.i_product_name NULLS FIRST,
  dw2.d_year NULLS FIRST,
  dw2.d_qoy NULLS FIRST,
  dw2.d_moy NULLS FIRST,
  dw2.s_store_id NULLS FIRST,
  dw2.sumsales NULLS FIRST,
  dw2.rk NULLS FIRST
LIMIT 100;
