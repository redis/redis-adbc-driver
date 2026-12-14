"""Optional PostgreSQL ADBC and ClickHouse Arrow comparison adapters.

Only connection.json contains endpoints/credentials. Generated engine SQL is
published separately; transpilation runs outside the query timer.
"""
import importlib.metadata
import json
from decimal import Decimal


def config(private):
    return json.loads((private / 'connection.json').read_text())


def query_sql(args, sql):
    if args.engine not in ('postgresql', 'clickhouse'):
        return sql
    path = args.output / args.suite / 'queries' / args.engine / f'{args.query}.sql'
    return path.read_text()


def export_queries(folder, engines, schema=None):
    import sqlglot
    from sqlglot import exp
    for engine in engines:
        target = folder / engine
        target.mkdir(exist_ok=True)
        for source in folder.glob('*.sql'):
            statements = []
            for tree in sqlglot.parse(source.read_text(), read='duckdb'):
                if tree is None:
                    continue
                if engine == 'clickhouse':
                    # DuckDB folds unquoted names case-insensitively;
                    # ClickHouse distinguishes CATALOG from catalog.
                    for name in tree.find_all(exp.Identifier):
                        if not name.quoted:
                            name.set('this', name.this.lower())
                    if schema is not None:
                        from sqlglot.optimizer.qualify import qualify
                        tree = qualify(tree, dialect='duckdb', schema=schema, identify=False,
                                       quote_identifiers=False)
                    # SQL sample deviation is NULL for fewer than two values;
                    # ClickHouse otherwise returns NaN for a one-row group.
                    for node in list(tree.find_all(exp.StddevSamp)):
                        if not isinstance(node.parent, exp.Window):
                            node.replace(exp.If(this=exp.GT(this=exp.Count(this=node.this.copy()),
                                                          expression=exp.Literal.number(1)),
                                                true=node.copy(), false=exp.Null()))
                    # DuckDB / produces floating-point quotients even for
                    # Decimal inputs; native ClickHouse Decimal division
                    # truncates at the numerator scale. Work from the leaves.
                    for node in reversed(list(tree.find_all(exp.Div))):
                        node.set('this', exp.Cast(this=node.this.copy(), to=exp.DataType.build('DOUBLE')))
                else:
                    # PostgreSQL has round(numeric, places), but no overload
                    # for round(double precision, places).
                    for node in reversed(list(tree.find_all(exp.Round))):
                        if node.args.get('decimals') is not None:
                            node.set('this', exp.Cast(this=node.this.copy(), to=exp.DataType.build('DECIMAL')))
                statements.append(tree.sql(dialect='postgres' if engine == 'postgresql' else 'clickhouse',
                                           unsupported_level=sqlglot.ErrorLevel.RAISE, pretty=True))
            (target / source.name).write_text(';\n'.join(statements) + ';\n')


def arrow_rows(table, numeric_text=False):
    columns = []
    for field, column in zip(table.schema, table.columns):
        values = column.to_pylist()
        metadata = field.metadata or {}
        typ = metadata.get(b'POSTGRESQL:type', metadata.get(b'ADBC:postgresql:typname', b''))
        if numeric_text and typ == b'numeric':
            values = [None if v is None else Decimal(v) for v in values]
        columns.append(values)
    return list(zip(*columns))


class PostgreSQL:
    def __init__(self, private):
        from adbc_driver_postgresql import dbapi
        self.conn = dbapi.connect(config(private)['postgresql_uri'], autocommit=True)
        self.cur = None
        with self.conn.cursor() as cur:
            cur.execute("SET statement_timeout='60s'")
            cur.execute("SET max_parallel_workers_per_gather=4")
            cur.execute("SET work_mem='64MB'")
            cur.execute("SET jit=off")
    def execute(self, sql):
        if self.cur is not None:
            self.cur.close()
        self.cur = self.conn.cursor()
        self.cur.execute(sql.rstrip().rstrip(';'))
        self.description = self.cur.description
        return self
    def fetchall(self):
        return arrow_rows(self.cur.fetch_arrow_table(), numeric_text=True)
    def interrupt(self):
        if self.cur is not None:
            self.cur.adbc_cancel()
    def close(self):
        if self.cur is not None:
            self.cur.close()
        self.conn.close()


CH_SETTINGS = {'max_threads': 4, 'max_execution_time': 60,
               'max_memory_usage': 8 * 1024**3, 'use_query_cache': 0,
               'join_use_nulls': 1, 'aggregate_functions_null_for_empty': 1, 'group_by_use_nulls': 1,
               'allow_lossy_numeric_supertype': 1}


class ClickHouse:
    def __init__(self, private):
        import clickhouse_connect
        self.client = clickhouse_connect.get_client(**config(private)['clickhouse'],
                                                    settings=CH_SETTINGS, compress=False)
        self.table = None
    def execute(self, sql):
        self.table = self.client.query_arrow(sql.rstrip().rstrip(';'))
        self.description = list(self.table.schema)
        return self
    def fetchall(self):
        return arrow_rows(self.table)
    def interrupt(self):
        # Server max_execution_time bounds execution; coordinator also kills
        # the worker at its process deadline. Avoid unsafe replay/cancel SQL.
        pass
    def close(self):
        self.client.close()


def connect(args):
    if args.engine == 'postgresql':
        return PostgreSQL(args.private), {'transport': 'ADBC COPY to Arrow; numeric strings decoded by type metadata',
                                          'client_version': importlib.metadata.version('adbc-driver-postgresql')}
    return ClickHouse(args.private), {'transport': 'HTTP Arrow; compression disabled',
                                      'client_version': importlib.metadata.version('clickhouse-connect'),
                                      'settings': CH_SETTINGS}


def ch_type(dtype):
    import pyarrow as pa
    if pa.types.is_integer(dtype):
        base = ('UInt' if pa.types.is_unsigned_integer(dtype) else 'Int') + str(dtype.bit_width)
    elif pa.types.is_decimal(dtype):
        base = f'Decimal({dtype.precision}, {dtype.scale})'
    elif pa.types.is_date(dtype):
        base = 'Date32'
    elif pa.types.is_timestamp(dtype):
        base = "DateTime64(6)"
    elif pa.types.is_floating(dtype):
        base = 'Float64' if dtype.bit_width == 64 else 'Float32'
    elif pa.types.is_boolean(dtype):
        base = 'Bool'
    elif pa.types.is_string(dtype) or pa.types.is_large_string(dtype):
        base = 'String'
    else:
        raise ValueError(f'unsupported comparison source type: {dtype}')
    return f'Nullable({base})'


def load(c, args, engines, emit):
    """Create only fresh tables; no implicit DROP/TRUNCATE or data regeneration."""
    import sqlglot
    from isolation import identifier
    pg = ch = None
    cfg = config(args.private)
    try:
        if 'postgresql' in engines:
            import psycopg
            pg = psycopg.connect(cfg['postgresql_uri'], autocommit=True)
        if 'clickhouse' in engines:
            import clickhouse_connect
            ch = clickhouse_connect.get_client(**cfg['clickhouse'])
        for (table,) in c.execute('SHOW TABLES').fetchall():
            expected = c.execute(f'SELECT COUNT(*) FROM {identifier(table)}').fetchone()[0]
            if pg:
                with pg.cursor() as cur:
                    if not args.reuse_loaded:
                        desc = c.execute(f'DESCRIBE {identifier(table)}').fetchall()
                        fields = ', '.join(f'{identifier(r[0])} {r[1]}' for r in desc)
                        ddl = sqlglot.transpile(f'CREATE TABLE {identifier(table)} ({fields})',
                                               read='duckdb', write='postgres')[0]
                        cur.execute(ddl)
                        with cur.copy(f'COPY {identifier(table)} FROM STDIN') as copy:
                            rows = c.execute(f'SELECT * FROM {identifier(table)}')
                            while batch := rows.fetchmany(8192):
                                for row in batch:
                                    copy.write_row(row)
                        for row in desc:
                            name, dtype = row[:2]
                            if name.endswith(('key', '_sk')) or dtype == 'DATE':
                                cur.execute(f'CREATE INDEX ON {identifier(table)} ({identifier(name)})')
                        cur.execute(f'ANALYZE {identifier(table)}')
                    cur.execute(f'SELECT COUNT(*) FROM {identifier(table)}')
                    observed = cur.fetchone()[0]
                    if observed != expected:
                        raise ValueError(f'PostgreSQL load cardinality mismatch: {table}')
                    emit({'event': 'comparison_load', 'engine': 'postgresql', 'table': table, 'rows': observed})
            if ch:
                if not args.reuse_loaded:
                    reader = c.sql(f'SELECT * FROM {identifier(table)}').to_arrow_reader(batch_size=8192)
                    fields = ', '.join(f'`{f.name}` {ch_type(f.type)}' for f in reader.schema)
                    ch.command(f'CREATE TABLE `{table}` ({fields}) ENGINE=MergeTree ORDER BY tuple()')
                    import pyarrow as pa
                    for batch in reader:
                        ch.insert_arrow(table, pa.Table.from_batches([batch]))
                observed = ch.query(f'SELECT count() FROM `{table}`').result_rows[0][0]
                if observed != expected:
                    raise ValueError(f'ClickHouse load cardinality mismatch: {table}')
                emit({'event': 'comparison_load', 'engine': 'clickhouse', 'table': table, 'rows': observed})
        schema = {table: {row[0]: row[1] for row in c.execute(f'DESCRIBE {identifier(table)}').fetchall()}
                  for (table,) in c.execute('SHOW TABLES').fetchall()}
        export_queries(args.output / args.suite / 'queries', engines, schema=schema)
        return {'sqlglot': importlib.metadata.version('sqlglot'),
                'postgresql': pg.execute('SELECT version()').fetchone()[0] if pg else None,
                'clickhouse': ch.query('SELECT version()').result_rows[0][0] if ch else None}
    finally:
        if pg:
            pg.close()
        if ch:
            ch.close()
