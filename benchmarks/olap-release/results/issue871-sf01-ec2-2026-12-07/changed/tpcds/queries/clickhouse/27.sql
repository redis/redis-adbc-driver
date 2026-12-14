WITH results AS (
  SELECT
    item.i_item_id AS i_item_id,
    store.s_state AS s_state,
    0 AS g_state,
    store_sales.ss_quantity AS agg1,
    store_sales.ss_list_price AS agg2,
    store_sales.ss_coupon_amt AS agg3,
    store_sales.ss_sales_price AS agg4
  FROM store_sales AS store_sales, customer_demographics AS customer_demographics, date_dim AS date_dim, store AS store, item AS item
  WHERE
    store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND store_sales.ss_cdemo_sk = customer_demographics.cd_demo_sk
    AND customer_demographics.cd_gender = 'M'
    AND customer_demographics.cd_marital_status = 'S'
    AND customer_demographics.cd_education_status = 'College'
    AND date_dim.d_year = 2002
    AND store.s_state = 'TN'
)
SELECT
  foo.i_item_id AS i_item_id,
  foo.s_state AS s_state,
  foo.g_state AS g_state,
  foo.agg1 AS agg1,
  foo.agg2 AS agg2,
  foo.agg3 AS agg3,
  foo.agg4 AS agg4
FROM (
  SELECT
    results.i_item_id AS i_item_id,
    results.s_state AS s_state,
    0 AS g_state,
    AVG(results.agg1) AS agg1,
    AVG(results.agg2) AS agg2,
    AVG(results.agg3) AS agg3,
    AVG(results.agg4) AS agg4
  FROM results AS results
  GROUP BY
    results.i_item_id,
    results.s_state
  UNION ALL
  SELECT
    results.i_item_id AS i_item_id,
    NULL AS s_state,
    1 AS g_state,
    AVG(results.agg1) AS agg1,
    AVG(results.agg2) AS agg2,
    AVG(results.agg3) AS agg3,
    AVG(results.agg4) AS agg4
  FROM results AS results
  GROUP BY
    results.i_item_id
  UNION ALL
  SELECT
    NULL AS i_item_id,
    NULL AS s_state,
    1 AS g_state,
    AVG(results.agg1) AS agg1,
    AVG(results.agg2) AS agg2,
    AVG(results.agg3) AS agg3,
    AVG(results.agg4) AS agg4
  FROM results AS results
) AS foo
ORDER BY
  i_item_id NULLS FIRST,
  s_state NULLS FIRST
LIMIT 100;
