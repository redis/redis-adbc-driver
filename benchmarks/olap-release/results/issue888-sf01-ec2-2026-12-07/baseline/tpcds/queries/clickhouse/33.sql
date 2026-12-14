WITH ss AS (
  SELECT
    item.i_manufact_id AS i_manufact_id,
    SUM(store_sales.ss_ext_sales_price) AS total_sales
  FROM store_sales AS store_sales, date_dim AS date_dim, customer_address AS customer_address, item AS item
  WHERE
    item.i_manufact_id IN (
      SELECT
        item.i_manufact_id AS i_manufact_id
      FROM item AS item
      WHERE
        item.i_category IN ('Electronics')
    )
    AND store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1998
    AND date_dim.d_moy = 5
    AND store_sales.ss_addr_sk = customer_address.ca_address_sk
    AND customer_address.ca_gmt_offset = -5
  GROUP BY
    item.i_manufact_id
), cs AS (
  SELECT
    item.i_manufact_id AS i_manufact_id,
    SUM(catalog_sales.cs_ext_sales_price) AS total_sales
  FROM catalog_sales AS catalog_sales, date_dim AS date_dim, customer_address AS customer_address, item AS item
  WHERE
    item.i_manufact_id IN (
      SELECT
        item.i_manufact_id AS i_manufact_id
      FROM item AS item
      WHERE
        item.i_category IN ('Electronics')
    )
    AND catalog_sales.cs_item_sk = item.i_item_sk
    AND catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1998
    AND date_dim.d_moy = 5
    AND catalog_sales.cs_bill_addr_sk = customer_address.ca_address_sk
    AND customer_address.ca_gmt_offset = -5
  GROUP BY
    item.i_manufact_id
), ws AS (
  SELECT
    item.i_manufact_id AS i_manufact_id,
    SUM(web_sales.ws_ext_sales_price) AS total_sales
  FROM web_sales AS web_sales, date_dim AS date_dim, customer_address AS customer_address, item AS item
  WHERE
    item.i_manufact_id IN (
      SELECT
        item.i_manufact_id AS i_manufact_id
      FROM item AS item
      WHERE
        item.i_category IN ('Electronics')
    )
    AND web_sales.ws_item_sk = item.i_item_sk
    AND web_sales.ws_sold_date_sk = date_dim.d_date_sk
    AND date_dim.d_year = 1998
    AND date_dim.d_moy = 5
    AND web_sales.ws_bill_addr_sk = customer_address.ca_address_sk
    AND customer_address.ca_gmt_offset = -5
  GROUP BY
    item.i_manufact_id
)
SELECT
  tmp1.i_manufact_id AS i_manufact_id,
  SUM(tmp1.total_sales) AS total_sales
FROM (
  SELECT
    ss.i_manufact_id AS i_manufact_id,
    ss.total_sales AS total_sales
  FROM ss AS ss
  UNION ALL
  SELECT
    cs.i_manufact_id AS i_manufact_id,
    cs.total_sales AS total_sales
  FROM cs AS cs
  UNION ALL
  SELECT
    ws.i_manufact_id AS i_manufact_id,
    ws.total_sales AS total_sales
  FROM ws AS ws
) AS tmp1
GROUP BY
  tmp1.i_manufact_id
ORDER BY
  total_sales
LIMIT 100;
