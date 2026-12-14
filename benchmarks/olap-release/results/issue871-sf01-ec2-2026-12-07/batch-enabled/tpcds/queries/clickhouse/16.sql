SELECT
  COUNT(DISTINCT cs1.cs_order_number) AS "order count",
  SUM(cs1.cs_ext_ship_cost) AS "total shipping cost",
  SUM(cs1.cs_net_profit) AS "total net profit"
FROM catalog_sales AS cs1, date_dim AS date_dim, customer_address AS customer_address, call_center AS call_center
WHERE
  date_dim.d_date BETWEEN '2002-02-01' AND CAST('2002-04-02' AS Nullable(DATE))
  AND cs1.cs_ship_date_sk = date_dim.d_date_sk
  AND cs1.cs_ship_addr_sk = customer_address.ca_address_sk
  AND customer_address.ca_state = 'GA'
  AND cs1.cs_call_center_sk = call_center.cc_call_center_sk
  AND call_center.cc_county = 'Williamson County'
  AND EXISTS(
    SELECT
      cs2.cs_sold_date_sk AS cs_sold_date_sk,
      cs2.cs_sold_time_sk AS cs_sold_time_sk,
      cs2.cs_ship_date_sk AS cs_ship_date_sk,
      cs2.cs_bill_customer_sk AS cs_bill_customer_sk,
      cs2.cs_bill_cdemo_sk AS cs_bill_cdemo_sk,
      cs2.cs_bill_hdemo_sk AS cs_bill_hdemo_sk,
      cs2.cs_bill_addr_sk AS cs_bill_addr_sk,
      cs2.cs_ship_customer_sk AS cs_ship_customer_sk,
      cs2.cs_ship_cdemo_sk AS cs_ship_cdemo_sk,
      cs2.cs_ship_hdemo_sk AS cs_ship_hdemo_sk,
      cs2.cs_ship_addr_sk AS cs_ship_addr_sk,
      cs2.cs_call_center_sk AS cs_call_center_sk,
      cs2.cs_catalog_page_sk AS cs_catalog_page_sk,
      cs2.cs_ship_mode_sk AS cs_ship_mode_sk,
      cs2.cs_warehouse_sk AS cs_warehouse_sk,
      cs2.cs_item_sk AS cs_item_sk,
      cs2.cs_promo_sk AS cs_promo_sk,
      cs2.cs_order_number AS cs_order_number,
      cs2.cs_quantity AS cs_quantity,
      cs2.cs_wholesale_cost AS cs_wholesale_cost,
      cs2.cs_list_price AS cs_list_price,
      cs2.cs_sales_price AS cs_sales_price,
      cs2.cs_ext_discount_amt AS cs_ext_discount_amt,
      cs2.cs_ext_sales_price AS cs_ext_sales_price,
      cs2.cs_ext_wholesale_cost AS cs_ext_wholesale_cost,
      cs2.cs_ext_list_price AS cs_ext_list_price,
      cs2.cs_ext_tax AS cs_ext_tax,
      cs2.cs_coupon_amt AS cs_coupon_amt,
      cs2.cs_ext_ship_cost AS cs_ext_ship_cost,
      cs2.cs_net_paid AS cs_net_paid,
      cs2.cs_net_paid_inc_tax AS cs_net_paid_inc_tax,
      cs2.cs_net_paid_inc_ship AS cs_net_paid_inc_ship,
      cs2.cs_net_paid_inc_ship_tax AS cs_net_paid_inc_ship_tax,
      cs2.cs_net_profit AS cs_net_profit
    FROM catalog_sales AS cs2
    WHERE
      cs1.cs_order_number = cs2.cs_order_number
      AND cs1.cs_warehouse_sk <> cs2.cs_warehouse_sk
  )
  AND NOT EXISTS(
    SELECT
      cr1.cr_returned_date_sk AS cr_returned_date_sk,
      cr1.cr_returned_time_sk AS cr_returned_time_sk,
      cr1.cr_item_sk AS cr_item_sk,
      cr1.cr_refunded_customer_sk AS cr_refunded_customer_sk,
      cr1.cr_refunded_cdemo_sk AS cr_refunded_cdemo_sk,
      cr1.cr_refunded_hdemo_sk AS cr_refunded_hdemo_sk,
      cr1.cr_refunded_addr_sk AS cr_refunded_addr_sk,
      cr1.cr_returning_customer_sk AS cr_returning_customer_sk,
      cr1.cr_returning_cdemo_sk AS cr_returning_cdemo_sk,
      cr1.cr_returning_hdemo_sk AS cr_returning_hdemo_sk,
      cr1.cr_returning_addr_sk AS cr_returning_addr_sk,
      cr1.cr_call_center_sk AS cr_call_center_sk,
      cr1.cr_catalog_page_sk AS cr_catalog_page_sk,
      cr1.cr_ship_mode_sk AS cr_ship_mode_sk,
      cr1.cr_warehouse_sk AS cr_warehouse_sk,
      cr1.cr_reason_sk AS cr_reason_sk,
      cr1.cr_order_number AS cr_order_number,
      cr1.cr_return_quantity AS cr_return_quantity,
      cr1.cr_return_amount AS cr_return_amount,
      cr1.cr_return_tax AS cr_return_tax,
      cr1.cr_return_amt_inc_tax AS cr_return_amt_inc_tax,
      cr1.cr_fee AS cr_fee,
      cr1.cr_return_ship_cost AS cr_return_ship_cost,
      cr1.cr_refunded_cash AS cr_refunded_cash,
      cr1.cr_reversed_charge AS cr_reversed_charge,
      cr1.cr_store_credit AS cr_store_credit,
      cr1.cr_net_loss AS cr_net_loss
    FROM catalog_returns AS cr1
    WHERE
      cs1.cs_order_number = cr1.cr_order_number
  )
ORDER BY
  COUNT(DISTINCT cs1.cs_order_number)
LIMIT 100;
