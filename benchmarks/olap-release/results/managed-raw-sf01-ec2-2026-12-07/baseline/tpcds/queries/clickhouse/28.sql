SELECT
  b1.b1_lp AS b1_lp,
  b1.b1_cnt AS b1_cnt,
  b1.b1_cntd AS b1_cntd,
  b2.b2_lp AS b2_lp,
  b2.b2_cnt AS b2_cnt,
  b2.b2_cntd AS b2_cntd,
  b3.b3_lp AS b3_lp,
  b3.b3_cnt AS b3_cnt,
  b3.b3_cntd AS b3_cntd,
  b4.b4_lp AS b4_lp,
  b4.b4_cnt AS b4_cnt,
  b4.b4_cntd AS b4_cntd,
  b5.b5_lp AS b5_lp,
  b5.b5_cnt AS b5_cnt,
  b5.b5_cntd AS b5_cntd,
  b6.b6_lp AS b6_lp,
  b6.b6_cnt AS b6_cnt,
  b6.b6_cntd AS b6_cntd
FROM (
  SELECT
    AVG(store_sales.ss_list_price) AS b1_lp,
    COUNT(store_sales.ss_list_price) AS b1_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b1_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 0 AND 5
    AND (
      store_sales.ss_list_price BETWEEN 8 AND 8 + 10
      OR store_sales.ss_coupon_amt BETWEEN 459 AND 459 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 57 AND 57 + 20
    )
) AS b1, (
  SELECT
    AVG(store_sales.ss_list_price) AS b2_lp,
    COUNT(store_sales.ss_list_price) AS b2_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b2_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 6 AND 10
    AND (
      store_sales.ss_list_price BETWEEN 90 AND 90 + 10
      OR store_sales.ss_coupon_amt BETWEEN 2323 AND 2323 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 31 AND 31 + 20
    )
) AS b2, (
  SELECT
    AVG(store_sales.ss_list_price) AS b3_lp,
    COUNT(store_sales.ss_list_price) AS b3_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b3_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 11 AND 15
    AND (
      store_sales.ss_list_price BETWEEN 142 AND 142 + 10
      OR store_sales.ss_coupon_amt BETWEEN 12214 AND 12214 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 79 AND 79 + 20
    )
) AS b3, (
  SELECT
    AVG(store_sales.ss_list_price) AS b4_lp,
    COUNT(store_sales.ss_list_price) AS b4_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b4_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 16 AND 20
    AND (
      store_sales.ss_list_price BETWEEN 135 AND 135 + 10
      OR store_sales.ss_coupon_amt BETWEEN 6071 AND 6071 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 38 AND 38 + 20
    )
) AS b4, (
  SELECT
    AVG(store_sales.ss_list_price) AS b5_lp,
    COUNT(store_sales.ss_list_price) AS b5_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b5_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 21 AND 25
    AND (
      store_sales.ss_list_price BETWEEN 122 AND 122 + 10
      OR store_sales.ss_coupon_amt BETWEEN 836 AND 836 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 17 AND 17 + 20
    )
) AS b5, (
  SELECT
    AVG(store_sales.ss_list_price) AS b6_lp,
    COUNT(store_sales.ss_list_price) AS b6_cnt,
    COUNT(DISTINCT store_sales.ss_list_price) AS b6_cntd
  FROM store_sales AS store_sales
  WHERE
    store_sales.ss_quantity BETWEEN 26 AND 30
    AND (
      store_sales.ss_list_price BETWEEN 154 AND 154 + 10
      OR store_sales.ss_coupon_amt BETWEEN 7326 AND 7326 + 1000
      OR store_sales.ss_wholesale_cost BETWEEN 7 AND 7 + 20
    )
) AS b6
LIMIT 100;
