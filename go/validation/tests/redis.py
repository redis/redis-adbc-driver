# Copyright (c) 2026 ADBC Drivers Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#         http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

import functools
import re
from pathlib import Path

from adbc_drivers_validation import model


class RedisQuirks(model.DriverQuirks):
    name = "redis"
    driver = "adbc_driver_redis"
    driver_name = "ADBC Driver for Redis"
    vendor_name = "Redis"
    # Any Redis 8.x (the Query Engine is built in from 8.0).
    vendor_version = re.compile(r"8\.\d+\.\d+")
    short_version = "8"
    features = model.DriverFeatures(
        connection_get_statistics=True,
        connection_get_table_schema=True,
        # Catalogs have independent managed schemas and table identities.
        connection_set_current_catalog=True,
        connection_set_current_schema=True,
        # The standalone connection transaction toggle applies to managed SQL.
        connection_transactions=True,
        get_objects=True,
        get_objects_tabletypes_filter=True,
        # GetObjects reports declarations; UNIQUE/FK integrity is not enforced.
        get_objects_constraints_check=True,
        get_objects_constraints_primary=True,
        get_objects_constraints_unique=True,
        get_objects_constraints_foreign=True,
        statement_bind=True,
        statement_bulk_ingest=True,
        statement_bulk_ingest_catalog=True,
        statement_bulk_ingest_schema=True,
        # Temporary tables are per connection, in a schema it sees as pg_temp.
        statement_bulk_ingest_temporary=True,
        statement_execute_schema=True,
        # The generic model has no Substrait feature flag. The bounded 0.108.0
        # contract and GetInfo version range are covered in test_substrait.py.
        statement_get_parameter_schema=True,
        statement_prepare=True,
        statement_rows_affected=True,
        statement_rows_affected_ddl=False,
        supported_xdbc_fields=["xdbc_type_name", "xdbc_nullable", "xdbc_is_nullable"],
        current_catalog="redis",
        current_schema="public",
        secondary_schema="secondary",
        secondary_catalog="validation_secondary",
        secondary_catalog_schema="secondary",
    )
    setup = model.DriverSetup(
        database={
            "uri": model.FromEnv("REDIS_URI"),
            "adbc.redis.schema_ownership": "managed",
            "adbc.redis.default_schema": "public",
            "adbc.redis.live_tables": "false",
            "adbc.redis.flex": model.FromEnv("REDIS_ADBC_FLEX", optional=True),
            "adbc.redis.tls_ca_file": model.FromEnv("REDIS_RETAINED_TLS_CA_FILE", optional=True),
            "adbc.redis.partition_control_persistence": model.FromEnv("REDIS_RETAINED_CONTROL_PERSISTENCE", optional=True),
        },
        connection={},
        statement={},
    )

    @property
    def queries_paths(self) -> tuple[Path]:
        return (Path(__file__).parent.parent / "queries/redis",)

    def is_table_not_found(self, table_name: str | None, error: Exception) -> bool:
        message = str(error)
        if "does not exist" not in message:
            return False
        return table_name is None or table_name in message

    def qualify_temp_table(self, cursor, name: str) -> list[str]:
        # A connection's temporary tables and views are in its pg_temp schema.
        return [self.features.current_catalog, "pg_temp", name]

    @property
    def sample_ddl_constraints(self) -> list[str]:
        return [
            "CREATE TABLE constraint_check (a INTEGER CHECK (a > 0), b INTEGER, CHECK (a + b > 0))",
            "CREATE TABLE constraint_primary (a INTEGER PRIMARY KEY)",
            "CREATE TABLE constraint_primary_multi (a INTEGER, b INTEGER, PRIMARY KEY (b, a))",
            "CREATE TABLE constraint_primary_multi2 (a INTEGER, b INTEGER, PRIMARY KEY (a, b))",
            "CREATE TABLE constraint_unique (a INTEGER UNIQUE, b INTEGER, c INTEGER, UNIQUE (c, b))",
            "CREATE TABLE constraint_foreign (a INTEGER, b INTEGER REFERENCES constraint_primary (a))",
            "CREATE TABLE constraint_foreign_multi (a INTEGER, b INTEGER, c INTEGER,"
            " FOREIGN KEY (c, b) REFERENCES constraint_primary_multi2 (a, b))",
        ]

    def split_statement(self, statement: str) -> list[str]:
        # The driver executes ';'-separated scripts itself.
        return [statement]


@functools.cache
def get_quirks(test_config: str) -> RedisQuirks:
    if test_config == "redis":
        return RedisQuirks()
    raise ValueError(f"unsupported test config: {test_config}")
