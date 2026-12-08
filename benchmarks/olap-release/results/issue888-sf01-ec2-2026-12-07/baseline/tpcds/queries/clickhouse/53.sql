SELECT
  tmp1.i_manufact_id AS i_manufact_id,
  tmp1.sum_sales AS sum_sales,
  tmp1.avg_quarterly_sales AS avg_quarterly_sales
FROM (
  SELECT
    item.i_manufact_id AS i_manufact_id,
    SUM(store_sales.ss_sales_price) AS sum_sales,
    AVG(SUM(store_sales.ss_sales_price)) OVER (PARTITION BY item.i_manufact_id) AS avg_quarterly_sales
  FROM item AS item, store_sales AS store_sales, date_dim AS date_dim, store AS store
  WHERE
    store_sales.ss_item_sk = item.i_item_sk
    AND store_sales.ss_sold_date_sk = date_dim.d_date_sk
    AND store_sales.ss_store_sk = store.s_store_sk
    AND date_dim.d_month_seq IN (
      1200,
      1200 + 1,
      1200 + 2,
      1200 + 3,
      1200 + 4,
      1200 + 5,
      1200 + 6,
      1200 + 7,
      1200 + 8,
      1200 + 9,
      1200 + 10,
      1200 + 11
    )
    AND (
      (
        item.i_category IN ('Books', 'Children', 'Electronics')
        AND item.i_class IN ('personal', 'portable', 'reference', 'self-help')
        AND item.i_brand IN (
          'scholaramalgamalg #14',
          'scholaramalgamalg #7',
          'exportiunivamalg #9',
          'scholaramalgamalg #9'
        )
      )
      OR (
        item.i_category IN ('Women', 'Music', 'Men')
        AND item.i_class IN ('accessories', 'classical', 'fragrances', 'pants')
        AND item.i_brand IN ('amalgimporto #1', 'edu packscholar #1', 'exportiimporto #1', 'importoamalg #1')
      )
    )
  GROUP BY
    item.i_manufact_id,
    date_dim.d_qoy
) AS tmp1
WHERE
  CASE
    WHEN tmp1.avg_quarterly_sales > 0
    THEN CAST(ABS(tmp1.sum_sales - tmp1.avg_quarterly_sales) AS Nullable(Float64)) / tmp1.avg_quarterly_sales
    ELSE NULL
  END > 0.1
ORDER BY
  tmp1.avg_quarterly_sales,
  tmp1.sum_sales,
  tmp1.i_manufact_id
LIMIT 100;
