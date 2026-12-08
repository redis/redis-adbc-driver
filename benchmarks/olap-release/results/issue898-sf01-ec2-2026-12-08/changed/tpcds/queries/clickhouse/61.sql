SELECT
  promotional_sales.promotions AS promotions,
  all_sales.total AS total,
  CAST(CAST(promotional_sales.promotions AS Nullable(Decimal(15, 4))) AS Nullable(Float64)) / CAST(all_sales.total AS Nullable(Decimal(15, 4))) * 100 AS _col_2
FROM (
  SELECT
    SUM(store_sales.ss_ext_sales_price) AS promotions
  FROM store_sales AS store_sales, store AS store, promotion AS promotion, date_dim AS date_dim, customer AS customer, customer_address AS customer_address, item AS item
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_promo_sk = promotion.p_promo_sk
    AND store_sales.ss_customer_sk = customer.c_customer_sk
    AND customer_address.ca_address_sk = customer.c_current_addr_sk
    AND store_sales.ss_item_sk = item.i_item_sk
    AND customer_address.ca_gmt_offset = -5
    AND item.i_category = 'Jewelry'
    AND (
      promotion.p_channel_dmail = 'Y'
      OR promotion.p_channel_email = 'Y'
      OR promotion.p_channel_tv = 'Y'
    )
    AND store.s_gmt_offset = -5
    AND date_dim.d_year = 1998
    AND date_dim.d_moy = 11
) AS promotional_sales, (
  SELECT
    SUM(store_sales.ss_ext_sales_price) AS total
  FROM store_sales AS store_sales, store AS store, date_dim AS date_dim, customer AS customer, customer_address AS customer_address, item AS item
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_customer_sk = customer.c_customer_sk
    AND customer_address.ca_address_sk = customer.c_current_addr_sk
    AND store_sales.ss_item_sk = item.i_item_sk
    AND customer_address.ca_gmt_offset = -5
    AND item.i_category = 'Jewelry'
    AND store.s_gmt_offset = -5
    AND date_dim.d_year = 1998
    AND date_dim.d_moy = 11
) AS all_sales
ORDER BY
  promotions,
  total
LIMIT 100;
