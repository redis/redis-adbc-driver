WITH cross_items AS (
  SELECT
    item.i_item_sk AS ss_item_sk
  FROM item AS item, (
    SELECT
      iss.i_brand_id AS brand_id,
      iss.i_class_id AS class_id,
      iss.i_category_id AS category_id
    FROM store_sales AS store_sales, item AS iss, date_dim AS d1
    WHERE
      store_sales.ss_item_sk = iss.i_item_sk
      AND store_sales.ss_sold_date_sk = d1.d_date_sk
      AND d1.d_year BETWEEN 1999 AND 1999 + 2
    INTERSECT DISTINCT
    SELECT
      ics.i_brand_id AS i_brand_id,
      ics.i_class_id AS i_class_id,
      ics.i_category_id AS i_category_id
    FROM catalog_sales AS catalog_sales, item AS ics, date_dim AS d2
    WHERE
      catalog_sales.cs_item_sk = ics.i_item_sk
      AND catalog_sales.cs_sold_date_sk = d2.d_date_sk
      AND d2.d_year BETWEEN 1999 AND 1999 + 2
    INTERSECT DISTINCT
    SELECT
      iws.i_brand_id AS i_brand_id,
      iws.i_class_id AS i_class_id,
      iws.i_category_id AS i_category_id
    FROM web_sales AS web_sales, item AS iws, date_dim AS d3
    WHERE
      web_sales.ws_item_sk = iws.i_item_sk
      AND web_sales.ws_sold_date_sk = d3.d_date_sk
      AND d3.d_year BETWEEN 1999 AND 1999 + 2
  ) AS sq1
  WHERE
    item.i_brand_id = sq1.brand_id
    AND item.i_class_id = sq1.class_id
    AND item.i_category_id = sq1.category_id
), avg_sales AS (
  SELECT
    AVG(sq2.quantity * sq2.list_price) AS average_sales
  FROM (
    SELECT
      store_sales.ss_quantity AS quantity,
      store_sales.ss_list_price AS list_price
    FROM store_sales AS store_sales, date_dim AS date_dim
    WHERE
      store_sales.ss_sold_date_sk = date_dim.d_date_sk
      AND date_dim.d_year BETWEEN 1999 AND 1999 + 2
    UNION ALL
    SELECT
      catalog_sales.cs_quantity AS quantity,
      catalog_sales.cs_list_price AS list_price
    FROM catalog_sales AS catalog_sales, date_dim AS date_dim
    WHERE
      catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
      AND date_dim.d_year BETWEEN 1999 AND 1999 + 2
    UNION ALL
    SELECT
      web_sales.ws_quantity AS quantity,
      web_sales.ws_list_price AS list_price
    FROM web_sales AS web_sales, date_dim AS date_dim
    WHERE
      web_sales.ws_sold_date_sk = date_dim.d_date_sk
      AND date_dim.d_year BETWEEN 1999 AND 1999 + 2
  ) AS sq2
)
SELECT
  y.channel AS channel,
  y.i_brand_id AS i_brand_id,
  y.i_class_id AS i_class_id,
  y.i_category_id AS i_category_id,
  SUM(y.sales) AS sum_sales,
  SUM(y.number_sales) AS sum_number_sales
FROM (
  SELECT
    'store' AS channel,
    item.i_brand_id AS i_brand_id,
    item.i_class_id AS i_class_id,
    item.i_category_id AS i_category_id,
    SUM(store_sales.ss_quantity * store_sales.ss_list_price) AS sales,
    COUNT(*) AS number_sales
  FROM store_sales AS store_sales, item AS item, date_dim AS date_dim
  WHERE
    store_sales.ss_item_sk IN (
      SELECT
        cross_items.ss_item_sk AS ss_item_sk
      FROM cross_items AS cross_items
    )
    AND store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1999 + 2
    AND date_dim.d_moy = 11
  GROUP BY
    item.i_brand_id,
    item.i_class_id,
    item.i_category_id
  HAVING
    SUM(store_sales.ss_quantity * store_sales.ss_list_price) > (
      SELECT
        avg_sales.average_sales AS average_sales
      FROM avg_sales AS avg_sales
    )
  UNION ALL
  SELECT
    'catalog' AS channel,
    item.i_brand_id AS i_brand_id,
    item.i_class_id AS i_class_id,
    item.i_category_id AS i_category_id,
    SUM(catalog_sales.cs_quantity * catalog_sales.cs_list_price) AS sales,
    COUNT(*) AS number_sales
  FROM catalog_sales AS catalog_sales, item AS item, date_dim AS date_dim
  WHERE
    catalog_sales.cs_item_sk IN (
      SELECT
        cross_items.ss_item_sk AS ss_item_sk
      FROM cross_items AS cross_items
    )
    AND catalog_sales.cs_item_sk = item.i_item_sk
    AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1999 + 2
    AND date_dim.d_moy = 11
  GROUP BY
    item.i_brand_id,
    item.i_class_id,
    item.i_category_id
  HAVING
    SUM(catalog_sales.cs_quantity * catalog_sales.cs_list_price) > (
      SELECT
        avg_sales.average_sales AS average_sales
      FROM avg_sales AS avg_sales
    )
  UNION ALL
  SELECT
    'web' AS channel,
    item.i_brand_id AS i_brand_id,
    item.i_class_id AS i_class_id,
    item.i_category_id AS i_category_id,
    SUM(web_sales.ws_quantity * web_sales.ws_list_price) AS sales,
    COUNT(*) AS number_sales
  FROM web_sales AS web_sales, item AS item, date_dim AS date_dim
  WHERE
    web_sales.ws_item_sk IN (
      SELECT
        cross_items.ss_item_sk AS ss_item_sk
      FROM cross_items AS cross_items
    )
    AND web_sales.ws_item_sk = item.i_item_sk
    AND web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1999 + 2
    AND date_dim.d_moy = 11
  GROUP BY
    item.i_brand_id,
    item.i_class_id,
    item.i_category_id
  HAVING
    SUM(web_sales.ws_quantity * web_sales.ws_list_price) > (
      SELECT
        avg_sales.average_sales AS average_sales
      FROM avg_sales AS avg_sales
    )
) AS y
GROUP BY
  ROLLUP (
    y.channel,
    y.i_brand_id,
    y.i_class_id,
    y.i_category_id
  )
ORDER BY
  channel NULLS FIRST,
  i_brand_id NULLS FIRST,
  i_class_id NULLS FIRST,
  i_category_id NULLS FIRST
LIMIT 100;
