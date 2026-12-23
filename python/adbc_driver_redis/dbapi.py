"""ADBC DB-API facade, defaulting to autocommit."""

import adbc_driver_manager.dbapi as _manager
from adbc_driver_manager.dbapi import *

from . import _driver_path

paramstyle = "qmark"

# PEP 249 binary constructor, used by SQLAlchemy's LargeBinary binder.
Binary = bytes


def connect(uri, db_kwargs=None, conn_kwargs=None, *, autocommit=True, **kwargs):
    options = dict(conn_kwargs or {})
    # Apply the requested mode at connection initialization so an unsupported
    # manual transaction mode surfaces as an error from the native driver.
    options["adbc.connection.autocommit"] = "true" if autocommit else "false"
    return _manager.connect(
        driver=_driver_path(),
        db_kwargs={**(db_kwargs or {}), "uri": uri},
        conn_kwargs=options,
        autocommit=autocommit,
        **kwargs,
    )
