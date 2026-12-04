"""The reproductions from issues #823 and #824, against one driver library."""
import decimal, os, sys
import adbc_driver_manager
import adbc_driver_manager.dbapi as dbapi
import pyarrow as pa

LIBRARY, URI = sys.argv[1], os.environ["REDIS_URI"]
with dbapi.connect(driver=LIBRARY, db_kwargs={"uri": URI}, autocommit=True) as c, c.cursor() as cur:
    for t in ("agg_types", "value_types"):
        cur.execute(f"DROP TABLE IF EXISTS public.{t}")
    # 823
    t = pa.table({"v": pa.array([2**62] * 3, pa.int64()), "n": pa.array([1, 2, 4], pa.int32()),
                  "d": pa.array([decimal.Decimal("1.25")] * 3, pa.decimal128(12, 2))})
    cur.adbc_ingest("agg_types", t, mode="create")
    for expr in ["sum(v)", "avg(v)", "avg(n)", "avg(d)", "sum(d)", "sum(n)"]:
        q = f"SELECT {expr} AS x FROM public.agg_types"
        declared = cur.adbc_execute_schema(q).field(0).type
        cur.execute(q)
        tbl = cur.fetch_arrow_table()
        print("823", expr, declared, tbl.schema.field(0).type, tbl.column(0)[0].as_py())
    cur.execute("DROP TABLE public.agg_types")
    # 824
    cur.adbc_ingest("value_types", pa.table({"v": pa.array([2**62] * 3, pa.int64())}), mode="create")
    for q in ["SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM public.value_types",
              "SELECT sum(CAST(v AS NUMERIC)) AS x FROM public.value_types",
              "select * from (SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM public.value_types) as __dbt_sbq where false limit 0"]:
        try:
            declared = cur.adbc_execute_schema(q).field(0).type
        except adbc_driver_manager.NotSupportedError as e:
            declared = f"NotSupportedError(sqlstate={e.sqlstate}): {e.args[0].splitlines()[0][:150]}"
        cur.execute(q)
        tbl = cur.fetch_arrow_table()
        print("824", q[:60], "| ExecuteSchema:", declared, "| executed:", tbl.schema.field(0).type,
              "| value:", tbl.column(0)[0].as_py() if tbl.num_rows else None)
    cur.execute("DROP TABLE public.value_types")
