WITH wscs AS (
  SELECT
    sq1.sold_date_sk AS sold_date_sk,
    sq1.sales_price AS sales_price
  FROM (
    SELECT
      web_sales.ws_sold_date_sk AS sold_date_sk,
      web_sales.ws_ext_sales_price AS sales_price
    FROM web_sales AS web_sales
    UNION ALL
    SELECT
      catalog_sales.cs_sold_date_sk AS sold_date_sk,
      catalog_sales.cs_ext_sales_price AS sales_price
    FROM catalog_sales AS catalog_sales
  ) AS sq1
), wswscs AS (
  SELECT
    date_dim.d_week_seq AS d_week_seq,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Sunday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS sun_sales,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Monday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS mon_sales,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Tuesday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS tue_sales,
    SUM(
      CASE
        WHEN (
          date_dim.d_day_name = 'Wednesday'
        )
        THEN wscs.sales_price
        ELSE NULL
      END
    ) AS wed_sales,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Thursday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS thu_sales,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Friday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS fri_sales,
    SUM(
      CASE WHEN (
        date_dim.d_day_name = 'Saturday'
      ) THEN wscs.sales_price ELSE NULL END
    ) AS sat_sales
  FROM wscs AS wscs, date_dim AS date_dim
  WHERE
    date_dim.d_date_sk = wscs.sold_date_sk
  GROUP BY
    date_dim.d_week_seq
)
SELECT
  y.d_week_seq1 AS d_week_seq1,
  ROUND(CAST(y.sun_sales1 AS Nullable(Float64)) / z.sun_sales2, 2) AS r1,
  ROUND(CAST(y.mon_sales1 AS Nullable(Float64)) / z.mon_sales2, 2) AS r2,
  ROUND(CAST(y.tue_sales1 AS Nullable(Float64)) / z.tue_sales2, 2) AS r3,
  ROUND(CAST(y.wed_sales1 AS Nullable(Float64)) / z.wed_sales2, 2) AS r4,
  ROUND(CAST(y.thu_sales1 AS Nullable(Float64)) / z.thu_sales2, 2) AS r5,
  ROUND(CAST(y.fri_sales1 AS Nullable(Float64)) / z.fri_sales2, 2) AS r6,
  ROUND(CAST(y.sat_sales1 AS Nullable(Float64)) / z.sat_sales2, 2) AS _col_7
FROM (
  SELECT
    wswscs.d_week_seq AS d_week_seq1,
    wswscs.sun_sales AS sun_sales1,
    wswscs.mon_sales AS mon_sales1,
    wswscs.tue_sales AS tue_sales1,
    wswscs.wed_sales AS wed_sales1,
    wswscs.thu_sales AS thu_sales1,
    wswscs.fri_sales AS fri_sales1,
    wswscs.sat_sales AS sat_sales1
  FROM wswscs AS wswscs, date_dim AS date_dim
  WHERE
    date_dim.d_week_seq = wswscs.d_week_seq AND date_dim.d_year = 2001
) AS y, (
  SELECT
    wswscs.d_week_seq AS d_week_seq2,
    wswscs.sun_sales AS sun_sales2,
    wswscs.mon_sales AS mon_sales2,
    wswscs.tue_sales AS tue_sales2,
    wswscs.wed_sales AS wed_sales2,
    wswscs.thu_sales AS thu_sales2,
    wswscs.fri_sales AS fri_sales2,
    wswscs.sat_sales AS sat_sales2
  FROM wswscs AS wswscs, date_dim AS date_dim
  WHERE
    date_dim.d_week_seq = wswscs.d_week_seq AND date_dim.d_year = 2001 + 1
) AS z
WHERE
  y.d_week_seq1 = z.d_week_seq2 - 53
ORDER BY
  d_week_seq1 NULLS FIRST;
