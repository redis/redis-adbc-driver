SELECT
  item.i_item_id AS i_item_id,
  customer_address.ca_country AS ca_country,
  customer_address.ca_state AS ca_state,
  customer_address.ca_county AS ca_county,
  AVG(CAST(catalog_sales.cs_quantity AS Nullable(Decimal(12, 2)))) AS agg1,
  AVG(CAST(catalog_sales.cs_list_price AS Nullable(Decimal(12, 2)))) AS agg2,
  AVG(CAST(catalog_sales.cs_coupon_amt AS Nullable(Decimal(12, 2)))) AS agg3,
  AVG(CAST(catalog_sales.cs_sales_price AS Nullable(Decimal(12, 2)))) AS agg4,
  AVG(CAST(catalog_sales.cs_net_profit AS Nullable(Decimal(12, 2)))) AS agg5,
  AVG(CAST(customer.c_birth_year AS Nullable(Decimal(12, 2)))) AS agg6,
  AVG(CAST(cd1.cd_dep_count AS Nullable(Decimal(12, 2)))) AS agg7
FROM catalog_sales AS catalog_sales, customer_demographics AS cd1, customer_demographics AS cd2, customer AS customer, customer_address AS customer_address, date_dim AS date_dim, item AS item
WHERE
  catalog_sales.cs_sold_date_sk = date_dim.d_date_sk
  AND catalog_sales.cs_item_sk = item.i_item_sk
  AND catalog_sales.cs_bill_cdemo_sk = cd1.cd_demo_sk
  AND catalog_sales.cs_bill_customer_sk = customer.c_customer_sk
  AND cd1.cd_gender = 'F'
  AND cd1.cd_education_status = 'Unknown'
  AND customer.c_current_cdemo_sk = cd2.cd_demo_sk
  AND customer.c_current_addr_sk = customer_address.ca_address_sk
  AND customer.c_birth_month IN (1, 6, 8, 9, 12, 2)
  AND date_dim.d_year = 1998
  AND customer_address.ca_state IN ('MS', 'IN', 'ND', 'OK', 'NM', 'VA', 'MS')
GROUP BY
  ROLLUP (
    item.i_item_id,
    customer_address.ca_country,
    customer_address.ca_state,
    customer_address.ca_county
  )
ORDER BY
  ca_country NULLS FIRST,
  ca_state NULLS FIRST,
  ca_county NULLS FIRST,
  i_item_id NULLS FIRST,
  GROUPING(customer_address.ca_country) NULLS FIRST,
  GROUPING(customer_address.ca_state) NULLS FIRST,
  GROUPING(customer_address.ca_county) NULLS FIRST
LIMIT 100;
