"""Fresh engine/validation processes and private, disk-backed reference exchange.

Pickle files are created only by our own child processes in mode-0700 temporary
directories. Never point this module at untrusted result files.
"""

from contextlib import contextmanager
from decimal import Decimal
import errno
from fractions import Fraction
import hashlib
import heapq
import itertools
import json
import math
import os
from pathlib import Path
import pickle
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile
import threading
import time

import diagnostics
import ordering


ENGINES = ("duckdb", "redis", "duckdb_adbc")


def _round_half_away(value, places):
    """PostgreSQL's round(numeric, places) of an exact Fraction: ties away from zero."""
    whole = math.floor(abs(value) * 10 ** places + Fraction(1, 2))
    return Decimal(-whole if value < 0 else whole).scaleb(-places)


def tpcds_q78_ratio(row):
    """TPC-DS Q78's round((ss_qty*1.00)/(coalesce(ws_qty,0)+coalesce(cs_qty,0)),2).

    DuckDB divides the decimal by the integer sum in DOUBLE, so an exact
    half-cent tie such as 23/40 = 0.575 lies just below 0.575 and rounds down.
    PostgreSQL's numeric quotient is exact here and rounds half away from zero
    (#749). The quotient is recomputed from the row's own store_qty (column 4)
    and other_chan_qty (column 7), exact integer sums validated as usual. Only
    a DOUBLE cell one cent toward zero from an exact tie changes; any other
    difference still fails validation. Returns (row, changed).
    """
    if len(row) != 10:
        return row, False
    ratio, store, other = row[3], row[4], row[7]
    if type(ratio) is not float or type(store) is not int or type(other) is not int or not other:
        return row, False
    if Fraction(store * 100, other).denominator != 2:
        return row, False  # not a tie: DOUBLE and numeric round alike
    exact = _round_half_away(Fraction(store, other), 2)
    if Decimal(str(ratio)) != exact - Decimal("0.01").copy_sign(exact):
        return row, False
    return row[:3] + (exact,) + row[4:], True


# Reference cells DuckDB computes with other numeric semantics than the
# PostgreSQL ones the direct Redis route implements. The duckdb and duckdb_adbc
# engines run DuckDB's planner and keep the raw reference.
POSTGRESQL_ENGINES = ("redis",)
REFERENCE_CORRECTIONS = {
    ("tpcds", "78"): {"column": "ratio", "rule": "numeric_round_half_away_from_zero", "issue": 749,
                      "correct": tpcds_q78_ratio},
}


def reference_correction(suite, query, engine):
    """The correction for validating engine's result for one query, if any."""
    entry = REFERENCE_CORRECTIONS.get((suite, query))
    return entry if entry is not None and engine in POSTGRESQL_ENGINES else None


def _correction_fields(entry):
    return {k: entry[k] for k in ("column", "rule", "issue")}


def reference_correction_metadata(suite):
    """Setup metadata: the suite's corrections and the engines they apply to."""
    return [{"query": query, **_correction_fields(entry), "engines": list(POSTGRESQL_ENGINES)}
            for (name, query), entry in sorted(REFERENCE_CORRECTIONS.items()) if name == suite]


def reference_correction_record(detail):
    """Public copy of a validator's correction: a known rule and a cell count."""
    value = detail.get("reference_correction") if isinstance(detail, dict) else None
    if not isinstance(value, dict):
        return None
    known = [_correction_fields(entry) for entry in REFERENCE_CORRECTIONS.values()]
    fields = {k: value.get(k) for k in ("column", "rule", "issue")}
    if fields not in known or type(fields["issue"]) is not int:
        return None
    if type(value.get("cells")) is int and value["cells"] >= 0:
        fields["cells"] = value["cells"]
    return fields


CGROUP_ROOT = Path("/sys/fs/cgroup")
HARNESS_LEAF = "olap-harness"
WORKER_PREFIX = "olap-worker-"
# The coordinator, the supervisor and any reference artifact must fit above
# the worker limit, or a client-level OOM can still choose them (#660).
COORDINATOR_HEADROOM_BYTES = 256 << 20
MIN_WORKER_MEMORY_BYTES = 16 << 20


def atomic_json(path, value):
    """Publish a complete status document; a killed writer leaves the old one."""
    fd, name = tempfile.mkstemp(prefix=f'.{path.name}.', suffix='.tmp', dir=path.parent)
    temporary = Path(name)
    try:
        with os.fdopen(fd, 'w', encoding='utf-8') as out:
            json.dump(value, out)
            out.flush()
            os.fsync(out.fileno())
        os.replace(temporary, path)
    finally:
        temporary.unlink(missing_ok=True)


def read_status(path):
    """Do not turn missing/corrupt crash evidence into a coordinator failure."""
    try:
        value = json.loads(path.read_text())
    except FileNotFoundError:
        return {}, 'missing'
    except (json.JSONDecodeError, UnicodeError):
        return {}, 'malformed'
    except OSError:
        return {}, 'unreadable'
    if not isinstance(value, dict):
        return {}, 'invalid_json_object'
    return value, None


class ArtifactError(ValueError):
    """A private result file did not read back as its writer recorded it.

    This is a failure of the file exchange between processes, never evidence
    about the query result itself, so it is reported as validation_failed and
    never as a mismatch.
    """

    def __init__(self, message, detail):
        super().__init__(message)
        self.detail = detail


class _DigestWriter:
    """Count and hash the exact bytes handed to an artifact file."""

    def __init__(self, out):
        self.out, self.size, self.sha256 = out, 0, hashlib.sha256()

    def write(self, data):
        view = memoryview(data)
        self.sha256.update(view)
        self.size += view.nbytes
        return self.out.write(view)


class _DigestReader:
    """Hash exactly the bytes the unpickler consumes (no read-ahead), so the
    stream position is the start of the next record."""

    def __init__(self, raw):
        self.raw, self.size, self.sha256 = raw, 0, hashlib.sha256()

    def _seen(self, data):
        self.sha256.update(data)
        self.size += memoryview(data).nbytes
        return data

    def read(self, n=-1):
        return self._seen(self.raw.read(n))

    def readline(self, n=-1):
        return self._seen(self.raw.readline(n))

    def readinto(self, buffer):
        count = self.raw.readinto(buffer)
        self._seen(memoryview(buffer).cast("B")[:count])
        return count


def dump_objects(path, values, sync=True):
    """Write one pickle per value and return the size/SHA-256 a reader must see."""
    with path.open("wb") as raw:
        out = _DigestWriter(raw)
        for value in values:
            pickle.dump(value, out)
        if sync:
            # The validator is another process; publish the data, not only the size.
            raw.flush()
            os.fsync(raw.fileno())
    return {"bytes": out.size, "sha256": out.sha256.hexdigest()}


def dump_rows(path, columns, rows):
    return dump_objects(path, itertools.chain([(columns, len(rows))], rows))


def _inspect_artifact(path, offset=None):
    """Size, digest, first all-zero 4 KiB page and the zero run at offset."""
    digest, size, zero_page, zeros = hashlib.sha256(), 0, None, None
    with path.open("rb") as source:
        while page := source.read(4096):
            digest.update(page)
            if zero_page is None and page.count(0) == len(page):
                zero_page = size
            size += len(page)
        if offset is not None:
            source.seek(offset)
            zeros = 0
            while chunk := source.read(1 << 16):
                rest = chunk.lstrip(b"\x00")
                zeros += len(chunk) - len(rest)
                if rest:
                    break
    return size, digest.hexdigest(), zero_page, zeros


def _artifact_error(path, role, expected, objects, stream, offset=None, cause=None):
    """Report what the decoder consumed, separately from a later re-read.

    The re-read (size, digest, zero run, zero page) happens after the failure,
    so on a filesystem that shows data late it can differ from what the
    decoder saw (TPC-DS Q72/Q78: the decoder found an empty file)."""
    consumed, consumed_digest = stream.size, stream.sha256.hexdigest()
    size, digest, zero_page, zeros = _inspect_artifact(path, offset)
    detail = {"role": role, "file": path.name, "objects_decoded": objects,
              "bytes_consumed": consumed, "sha256_consumed": consumed_digest[:16],
              "bytes_read_back": size, "sha256_read_back": digest[:16]}
    if offset is not None:
        detail["decode_offset"] = offset
        detail["decode_error"] = f"{type(cause).__name__}: {cause}"
        detail["zero_bytes_at_offset"] = zeros
        parts = [f"decode failed at byte {offset} after {objects} objects ({detail['decode_error']})"]
    else:
        parts = [f"bytes differ from the writer's record after {objects} objects"]
    parts.append(f"the decoder consumed {consumed} bytes sha256 {consumed_digest[:16]}")
    if expected is not None:
        detail.update(bytes_recorded=expected["bytes"], sha256_recorded=expected["sha256"][:16])
        parts.append(f"recorded {expected['bytes']} bytes sha256 {expected['sha256'][:16]}")
    facts = []
    if expected is not None and (size, digest) == (expected["bytes"], expected["sha256"]):
        facts.append("matching the record")
    if zeros:
        facts.append(f"{zeros} zero bytes starting at byte {offset}")
    if zero_page is not None:
        detail["first_zero_page_offset"] = zero_page
        facts.append(f"first all-zero 4 KiB page at byte {zero_page}")
    reread = f"a later re-read found {size} bytes sha256 {digest[:16]}"
    parts.append(reread + (f" ({'; '.join(facts)})" if facts else ""))
    return ArtifactError(f"{role} {path.name} did not read back as written: " + "; ".join(parts), detail)


def verified_objects(path, expected, role):
    """Yield each pickle in path, then prove the bytes match the writer's record.

    expected=None only skips the final digest comparison (unit fixtures); decode
    failures still report their location."""
    count = 0
    with path.open("rb") as raw:
        stream = _DigestReader(raw)
        while True:
            offset = stream.size
            try:
                value = pickle.load(stream)
            except EOFError as cause:
                if stream.size == offset:
                    break
                raise _artifact_error(path, role, expected, count, stream, offset, cause) from cause
            except MemoryError:
                raise
            except Exception as cause:
                raise _artifact_error(path, role, expected, count, stream, offset, cause) from cause
            count += 1
            yield value
    if expected is not None and (stream.size, stream.sha256.hexdigest()) != (expected["bytes"], expected["sha256"]):
        raise _artifact_error(path, role, expected, count, stream)


def merge_runs(runs, target):
    """Merge sorted (path, digest) runs into target; return target's digest."""
    return dump_objects(target, heapq.merge(*(verified_objects(p, d, "validator scratch") for p, d in runs)),
                        sync=False)


def sorted_rows(path, scratch, chunk_size=4096, fan_in=32, expected=None, role="result",
                transform=None, order_tracker=None, row_filter=None, max_rows=None):
    # Sort normalized rows externally: bounded chunks and bounded open files.
    # When order_tracker is provided, each raw row is checked in its original
    # on-disk order before chunk sorting, validating distinct sort-key order
    # and NULL placement in O(1) extra memory while preserving peer-group and
    # multiset comparison. Yields the (columns, kept_count) header first, after
    # the whole source has been read and verified, then the sorted rows.
    # transform maps each raw row before normalization (a reference correction).
    from run import cell

    runs = []
    source = verified_objects(path, expected, role)
    header = next(source, None)
    if not (isinstance(header, tuple) and len(header) == 2):
        raise ValueError("result artifact has no header")
    columns, count = header
    if max_rows is not None and count > max_rows:
        raise ValueError("result mismatch against DuckDB warm-up: row count exceeds LIMIT")
    observed = 0
    kept = 0
    while chunk := list(itertools.islice(source, chunk_size)):
        if any(len(row) != columns for row in chunk):
            raise ValueError("result row width does not match header")
        observed += len(chunk)
        if transform is not None:
            chunk = [transform(row) for row in chunk]
        if order_tracker is not None:
            for row in chunk:
                order_tracker.advance(row)
        if row_filter is not None:
            chunk = [row for row in chunk if row_filter(row)]
        if not chunk:
            continue
        kept += len(chunk)
        normalized = sorted(tuple(cell(v) for v in row) for row in chunk)
        target = scratch / f"sort-{len(runs)}"
        runs.append((target, dump_objects(target, normalized, sync=False)))
    if observed != count:
        raise ValueError("truncated result artifact")
    generation = 0
    while len(runs) > 1:
        merged = []
        for offset in range(0, len(runs), fan_in):
            group = runs[offset:offset + fan_in]
            target = scratch / f"merge-{generation}-{offset}"
            merged.append((target, merge_runs(group, target)))
            for old, _ in group:
                old.unlink()
        runs = merged
        generation += 1
    yield (columns, kept) if row_filter is not None else header
    if runs:
        yield from verified_objects(*runs[0], "validator scratch")


def _validate_limit_boundary_files(reference, actual, scratch, digests, correct, spec,
                                   actual_cutoff, boundary_peers, chunk_size=4096):
    """Disk-backed LIMIT boundary check when boundary tie rows differ from reference."""
    from run import equal_cells

    tracker = ordering.OrderTracker(spec)

    def ref_rows():
        source = verified_objects(reference, digests[0], "reference")
        header = next(source, None)
        if not (isinstance(header, tuple) and len(header) == 2):
            raise ValueError("result artifact has no header")
        for row in source:
            if correct is not None:
                row, _ = correct(row)
            yield row

    ref_cutoff = None
    for row in ref_rows():
        key = tracker.extract_key(row)
        if ref_cutoff is None or ordering.compare_key_tuples(ref_cutoff, key, spec, allow_tolerance=True) < 0:
            ref_cutoff = key
    if ref_cutoff is None or ordering.compare_key_tuples(actual_cutoff, ref_cutoff, spec, allow_tolerance=True) != 0:
        raise ValueError("result mismatch against DuckDB warm-up")

    ref_strict_filter = lambda row: ordering.compare_key_tuples(
        tracker.extract_key(row), ref_cutoff, spec, allow_tolerance=True) < 0
    act_strict_filter = lambda row: ordering.compare_key_tuples(
        tracker.extract_key(row), actual_cutoff, spec, allow_tolerance=True) < 0

    ref_transform = (lambda row: correct(row)[0]) if correct is not None else None
    with tempfile.TemporaryDirectory(dir=scratch) as a, tempfile.TemporaryDirectory(dir=scratch) as b:
        left = sorted_rows(reference, Path(a), chunk_size=chunk_size, expected=digests[0], role="reference",
                           transform=ref_transform, row_filter=ref_strict_filter)
        right = sorted_rows(actual, Path(b), chunk_size=chunk_size, expected=digests[1], role="result",
                            row_filter=act_strict_filter)
        try:
            if next(left) != next(right):
                raise ValueError("result mismatch against DuckDB warm-up")
            sentinel = object()
            for x, y in itertools.zip_longest(left, right, fillvalue=sentinel):
                if x is sentinel or y is sentinel or not equal_cells(x, y):
                    raise ValueError("result mismatch against DuckDB warm-up")
        finally:
            left.close()
            right.close()

    if boundary_peers is None:
        raise ordering.LimitBoundaryMismatchError(
            "result mismatch against DuckDB warm-up at LIMIT boundary peer group"
        )

    act_boundary = []
    source = verified_objects(actual, digests[1], "result")
    next(source, None)
    for row in source:
        if ordering.compare_key_tuples(tracker.extract_key(row), actual_cutoff, spec, allow_tolerance=True) == 0:
            act_boundary.append(row)

    valid_pool = [row for row in boundary_peers
                  if ordering.compare_key_tuples(tracker.extract_key(row), actual_cutoff, spec,
                                                 allow_tolerance=True) == 0]
    if not ordering.sub_multiset_match(act_boundary, valid_pool):
        raise ValueError("result mismatch against DuckDB warm-up: invalid LIMIT boundary peer row")


def validate_files(reference, actual, scratch, digests=(None, None), correct=None,
                   order=None, sql=None, columns=None, null_order="postgres",
                   boundary_peers=None, receipt=None, chunk_size=4096):
    """Compare the result with the reference; return the reference cells corrected.

    correct(row) -> (row, changed) applies to reference rows only.
    When order or sql specifies a top-level ORDER BY, validates distinct sort-key
    ordering and NULL placement in streaming on-disk order while comparing peer
    groups as multisets. If receipt (a dict) is supplied, it is populated with
    the public validation scope."""
    from run import equal_cells

    spec = ordering.coerce_order_spec(sql=sql, columns=columns, order=order, null_order=null_order)
    actual_tracker = ordering.OrderTracker(spec) if (spec is not None and spec.validates_order) else None
    corrected = 0

    def transform(row):
        nonlocal corrected
        row, changed = correct(row)
        corrected += changed
        return row

    mismatch = False
    row_count = 0
    with tempfile.TemporaryDirectory(dir=scratch) as a, tempfile.TemporaryDirectory(dir=scratch) as b:
        left = sorted_rows(reference, Path(a), chunk_size=chunk_size, expected=digests[0], role="reference",
                           transform=transform if correct is not None else None)
        right = sorted_rows(actual, Path(b), chunk_size=chunk_size, expected=digests[1], role="result",
                            order_tracker=actual_tracker,
                            max_rows=spec.limit if spec is not None else None)
        try:
            left_header = next(left)
            right_header = next(right)
            if left_header != right_header:
                raise ValueError("result shape mismatch against DuckDB warm-up")
            row_count = right_header[1]
            sentinel = object()
            for x, y in itertools.zip_longest(left, right, fillvalue=sentinel):
                if x is sentinel or y is sentinel or not equal_cells(x, y):
                    mismatch = True
                    break
        finally:
            left.close()
            right.close()

    limit_reached = bool(spec is not None and spec.limit is not None and row_count == spec.limit)
    if mismatch:
        if spec is not None and spec.validates_order and limit_reached and row_count > 0:
            _validate_limit_boundary_files(
                reference, actual, scratch, digests, correct, spec,
                actual_tracker.last_key, boundary_peers, chunk_size=chunk_size,
            )
            if receipt is not None:
                receipt.clear()
                receipt.update(ordering.validation_scope(spec, row_count=row_count, boundary_tie_pool=True))
            return corrected
        raise ValueError("result mismatch against DuckDB warm-up")

    if receipt is not None:
        receipt.clear()
        receipt.update(ordering.validation_scope(
            spec,
            row_count=row_count,
            boundary_tie_pool=bool(boundary_peers is not None and limit_reached
                                   and spec is not None and spec.validates_order),
        ))
    return corrected


def literal(value):
    return "'" + str(value).replace("'", "''") + "'"


def identifier(value):
    return '"' + str(value).replace('"', '""') + '"'


def redis_options(config):
    return {**config.get("db_kwargs", {}),
            "adbc.redis.schema_ownership": "managed",
            "adbc.redis.live_tables": "false",
            "adbc.redis.default_schema": "public",
            "adbc.redis.statement_timeout": "60s",
            "adbc.redis.telemetry.enabled": "false"}


def uses_arrow_scan(config):
    return (config.get("scan_transport") == "arrow"
            or config.get("db_kwargs", {}).get("adbc.redis.backend") == "arrow")


def redis_library():
    """The native library the Redis routes load (#754): its file name and SHA-256, never its path."""
    from adbc_driver_redis import _driver_path
    library = Path(_driver_path())
    digest = hashlib.sha256()
    with library.open("rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return {"file": library.name, "sha256": digest.hexdigest(),
            "source": "REDIS_ADBC_LIBRARY" if os.environ.get("REDIS_ADBC_LIBRARY") else "package"}


DRIVER_INFO = ("vendor_name", "vendor_version", "driver_name", "driver_version",
               "driver_arrow_version", "driver_adbc_version")


def driver_info(conn):
    """The driver's own ADBC GetInfo answer. driver_version is the version linked into the build."""
    from run import safe_error
    try:
        info = conn.adbc_get_info()
    except Exception as exc:
        return {"error": safe_error(str(exc))[:200]}
    return {key: info[key] for key in DRIVER_INFO if isinstance(info.get(key), (str, int))}


def client_threads(private):
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    threads = config.get("client_threads", 4)
    if type(threads) is not int or not 1 <= threads <= 32:
        raise ValueError("client_threads must be an integer from 1 to 32")
    return threads


def duckdb_adbc_scan_threads(private):
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    threads = config.get("duckdb_adbc_scan_threads", 1)
    if type(threads) is not int or not 1 <= threads <= 1024:
        raise ValueError("duckdb_adbc_scan_threads must be an integer from 1 to 1024")
    return threads


def duckdb_adbc_execution_diagnostics(private):
    """The profile's opt-in for the DuckDB-over-ADBC route's driver diagnostics (#770); off when absent."""
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    value = config.get(diagnostics.DUCKDB_ADBC_PROFILE_OPTION, False)
    if type(value) is not bool:
        raise ValueError(f"{diagnostics.DUCKDB_ADBC_PROFILE_OPTION} must be true or false")
    return value


def worker_memory_limit(private):
    """Per-child memory limit from the private profile; None keeps the shared cgroup."""
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    limit = config.get("worker_memory_limit_bytes")
    if limit is None:
        return None
    if type(limit) is not int or limit < MIN_WORKER_MEMORY_BYTES:
        raise ValueError("worker_memory_limit_bytes must be an integer of at least 16 MiB")
    return limit


def cgroup_limit(path):
    """A cgroup v2 memory.max value: bytes, or None for "max"."""
    value = path.read_text().strip()
    return None if value == "max" else int(value)


def _cgroup_events(path):
    try:
        return {key: int(value) for key, value in
                (line.split() for line in path.read_text().splitlines())}
    except (FileNotFoundError, ValueError):
        return {}


class _SharedLeaf:
    """Legacy profile: the child shares the client cgroup with the coordinator."""

    def __init__(self):
        self.detail = {"isolation": "shared"}

    def wrap(self, cmd):
        return cmd


class _WorkerLeaf:
    def __init__(self, path, detail):
        self.path, self.detail = path, detail

    def wrap(self, cmd):
        # The child joins its leaf before exec, so the engine never allocates
        # inside the coordinator's cgroup. Same PID, so runner timeouts and
        # return codes are unchanged.
        return ["/bin/sh", "-c", 'echo $$ > "$0" && exec "$@"',
                str(self.path / "cgroup.procs"), *cmd]


class WorkerCgroups:
    """Run every child in its own cgroup v2 leaf capped at the worker limit.

    A memory-cgroup OOM only selects tasks inside the cgroup that exceeded its
    limit. With each worker in a leaf, and the coordinator, supervisor and other
    client processes in a sibling HARNESS_LEAF, a worker's OOM can kill only
    that worker (#660). The client cgroup needs headroom above the worker limit
    so the client-level limit is never reached first. This rearranges the
    client cgroup: use only a disposable, dedicated client container whose
    cgroup v2 mount is writable.
    """

    def __init__(self, limit, root=CGROUP_ROOT, self_cgroup=Path("/proc/self/cgroup")):
        try:
            lines = self_cgroup.read_text().splitlines()
        except FileNotFoundError:
            lines = []
        unified = [line[3:] for line in lines if line.startswith("0::")]
        if len(unified) != 1 or not unified[0].startswith("/") or "/.." in unified[0]:
            raise RuntimeError("worker_memory_limit_bytes requires Linux cgroup v2 inside the client's cgroup namespace")
        own = root / unified[0].lstrip("/")
        self.client = own.parent if own.name == HARNESS_LEAF else own
        self.limit = limit
        if not (self.client / "memory.max").is_file():
            # The real root cgroup has no memory.max; never rearrange a host.
            raise RuntimeError("worker_memory_limit_bytes requires a memory-limited client cgroup, "
                               "not the host's root cgroup")
        # The tightest visible ancestor bounds coordinator and workers together.
        limits = [cgroup_limit(p / "memory.max") for p in (self.client, *self.client.parents)
                  if p.is_relative_to(root) and (p / "memory.max").is_file()]
        client_limit = min((x for x in limits if x is not None), default=None)
        if client_limit is not None and client_limit < limit + COORDINATOR_HEADROOM_BYTES:
            raise ValueError(f"client memory limit {client_limit} must be at least worker_memory_limit_bytes "
                             f"plus {COORDINATOR_HEADROOM_BYTES} bytes of coordinator headroom")
        self.client_limit = client_limit
        try:
            self._delegate()
        except OSError as exc:
            raise RuntimeError(f"cannot create worker cgroups ({errno.errorcode.get(exc.errno, exc.errno)}); "
                               "the client's /sys/fs/cgroup must be writable") from exc
        # A supervisor that kills a coordinator's process group leaves its
        # empty leaf behind. Children run one at a time, so none is in use.
        for stale in self.client.glob(WORKER_PREFIX + "*"):
            if not _cgroup_events(stale / "cgroup.events").get("populated"):
                try:
                    stale.rmdir()
                except OSError:
                    pass

    def _delegate(self):
        control = self.client / "cgroup.subtree_control"
        if "memory" in control.read_text().split():
            return
        # cgroup v2 forbids enabling a controller for children while the
        # parent still has processes, so move them all to a sibling leaf.
        leaf = self.client / HARNESS_LEAF
        leaf.mkdir(exist_ok=True)
        for _ in range(100):
            pids = (self.client / "cgroup.procs").read_text().split()
            for pid in pids:
                try:
                    (leaf / "cgroup.procs").write_text(pid)
                except ProcessLookupError:
                    pass
            if not pids:
                try:
                    control.write_text("+memory")
                    return
                except OSError as exc:
                    if exc.errno != errno.EBUSY:
                        raise
        raise RuntimeError("client processes kept appearing; cannot enable worker memory limits")

    @contextmanager
    def leaf(self, label):
        path = Path(tempfile.mkdtemp(prefix=f"{WORKER_PREFIX}{label}-", dir=self.client))
        detail = {"isolation": "cgroup", "limit_bytes": self.limit}
        try:
            (path / "memory.max").write_text(str(self.limit))
            # Kill the worker's whole process tree together, never part of it.
            (path / "memory.oom.group").write_text("1")
            yield _WorkerLeaf(path, detail)
        finally:
            self._close(path, detail)

    @staticmethod
    def _close(path, detail):
        events = _cgroup_events(path / "memory.events")
        detail["oom_kills"] = events.get("oom_kill")
        if "oom_group_kill" in events:
            detail["oom_group_kills"] = events["oom_group_kill"]
        try:
            detail["peak_bytes"] = int((path / "memory.peak").read_text())
        except (FileNotFoundError, ValueError):
            pass
        deadline = time.monotonic() + 10
        while _cgroup_events(path / "cgroup.events").get("populated"):
            # A timed-out runner killed its child; stop anything it left behind.
            try:
                (path / "cgroup.kill").write_text("1")
            except FileNotFoundError:
                for pid in (path / "cgroup.procs").read_text().split():
                    try:
                        os.kill(int(pid), signal.SIGKILL)
                    except ProcessLookupError:
                        pass
            if time.monotonic() > deadline:
                break
            time.sleep(0.05)
        try:
            path.rmdir()
        except OSError as exc:
            detail["cleanup_error"] = errno.errorcode.get(exc.errno, str(exc.errno))


def worker_memory(private):
    limit = worker_memory_limit(private)
    return WorkerCgroups(limit) if limit else None


@contextmanager
def worker_leaf(memory, label):
    if memory is None:
        yield _SharedLeaf()
    else:
        with memory.leaf(label) as leaf:
            yield leaf


def duckdb_adbc_global_symbols(private):
    profile = Path(private) / "connection.json"
    config = json.loads(profile.read_text()) if profile.exists() else {}
    enabled = config.get("duckdb_adbc_global_symbols", False)
    if type(enabled) is not bool:
        raise ValueError("duckdb_adbc_global_symbols must be a boolean")
    return enabled


def connect_engine(args):
    """Import/open only the selected engine; no local source DB in ADBC mode."""
    if args.engine in ("postgresql", "clickhouse"):
        from comparison_adapters import connect
        return connect(args)
    if args.engine == "redis":
        from adbc_driver_redis import dbapi
        library = redis_library()
        config = json.loads((args.private / "connection.json").read_text())
        conn = dbapi.connect(config["uri"], db_kwargs=redis_options(config))
        try:
            with conn.cursor() as cur:
                cur.execute("SET statement_timeout = '60s'")
            provenance = {"redis_library": library, "driver_info": driver_info(conn)}
            if config.get("db_kwargs", {}).get("adbc.redis.backend") == "arrow":
                backend = conn.adbc_connection.get_option("adbc.redis.backend")
                if backend != "arrow":
                    raise ValueError("driver did not select the Arrow backend")
                provenance["redis_backend"] = backend
            return conn, provenance
        except BaseException:
            conn.close()
            raise

    threads = client_threads(args.private)
    scan_threads = duckdb_adbc_scan_threads(args.private) if args.engine == "duckdb_adbc" else 1
    diagnose = duckdb_adbc_execution_diagnostics(args.private) if args.engine == "duckdb_adbc" else False
    aids = diagnostics.execution_aids(args.private, args.suite, args.query, args.engine) if diagnose else {}
    global_symbols = duckdb_adbc_global_symbols(args.private) if args.engine == "duckdb_adbc" else False
    scanner = os.environ.get("ADBC_SCANNER_EXTENSION") if args.engine == "duckdb_adbc" else None
    if global_symbols and not scanner:
        raise ValueError("duckdb_adbc_global_symbols requires ADBC_SCANNER_EXTENSION")
    import duckdb

    if args.engine == "duckdb":
        from run import source_path
        conn = duckdb.connect(str(source_path(args.private, args.suite, getattr(args, "scale_factor", None))),
                              read_only=True)
        conn.execute(f"SET threads={threads}; SET memory_limit='8GB'")
        return conn, {"client_threads": threads}

    # Use the exact same installed native Redis library as the direct route.
    from adbc_driver_redis import _driver_path
    os.environ["QUERY_FARM_TELEMETRY_OPT_OUT"] = "1"
    config = json.loads((args.private / "connection.json").read_text())
    conn = duckdb.connect(config={"allow_unsigned_extensions": bool(scanner)})
    try:
        conn.execute(f"SET threads={threads}; SET memory_limit='8GB'")
        if global_symbols:
            # Promote the already imported DuckDB runtime, never an arbitrary library.
            import ctypes
            import _duckdb
            ctypes.CDLL(_duckdb.__file__, mode=ctypes.RTLD_GLOBAL)
        if scanner:
            conn.execute(f"LOAD {literal(scanner)}")
        else:
            conn.execute("SET allow_extension_repositories = 'allowed'")
            conn.execute("CREATE EXTENSION REPOSITORY IF NOT EXISTS query_farm "
                         "WITH PREFIX 'https://duckdb-extensions.query.farm'")
            conn.execute("INSTALL adbc_scanner FROM query_farm")
            conn.execute("LOAD adbc_scanner FROM query_farm")
        options = redis_options(config)
        library = Path(_driver_path())
        scan_option = f", scan_threads {scan_threads}" if scan_threads > 1 else ""
        def attach(options):
            extra = ", ".join(f"{identifier(k)} {literal(v)}" for k, v in options.items())
            conn.execute(f"ATTACH {literal(config['uri'])} AS r "
                         f"(TYPE adbc, driver {literal(library)}, READ_ONLY, query_pushdown false{scan_option}, {extra})")
        def attach_refused(extra):
            """ATTACH with extra; the refusal when the driver rejected one of them, else None."""
            try:
                attach({**options, **extra})
                return None
            except Exception as exc:
                if not any(key in str(exc) for key in extra):
                    raise
                return exc
        if diagnose:
            from run import safe_error
            # One private directory for the attachment's executions; the worker
            # moves each run's files into run-<repeat>/ (diagnostics.collect_run).
            directory = args.artifacts / diagnostics.DUCKDB_ADBC_DIRECTORY
            refused = attach_refused({diagnostics.OPTION: str(directory), **aids})
            if refused is None:
                args.duckdb_adbc_diagnostics = {"dir": directory, "aids": aids}
            elif aids and diagnostics.OPTION not in str(refused):
                # A driver before #760 refuses the aids; keep the directory.
                aids_error = safe_error(str(refused))[:200]
                refused = attach_refused({diagnostics.OPTION: str(directory)})
                args.duckdb_adbc_diagnostics = ({"dir": directory, "aids": {}, "aids_rejected": aids_error}
                                                if refused is None else None)
            if refused is not None:
                # A driver before #756 refuses the option; run without it.
                attach(options)
                args.duckdb_adbc_diagnostics = {"rejected": safe_error(str(refused))[:200]}
        else:
            attach(options)
        schema = options.get("adbc.redis.default_schema", "public")
        conn.execute(f"USE r.{identifier(schema)}")
        # Public provenance excludes library paths, attach SQL and credentials.
        extension = conn.execute("SELECT extension_version FROM duckdb_extensions() "
                                 "WHERE extension_name='adbc_scanner' AND loaded").fetchone()
        loaded = redis_library()
        return conn, {"client_threads": threads, "requested_scan_threads": scan_threads, "custom_scanner_global_symbols": global_symbols, "execution": "DuckDB planner over Redis ADBC attached catalog",
                      "query_pushdown": False, "extension": "adbc_scanner",
                      "extension_version": extension[0] if extension else None,
                      "redis_library": loaded, "redis_library_sha256": loaded["sha256"]}
    except BaseException:
        conn.close()
        raise


def engine_worker(args):
    from run import safe_error

    status = {f"{args.engine}_seconds": [], "phase": "setup", "pid": os.getpid()}
    path = args.artifacts / f"{args.engine}.json"
    conn = None
    deadline_fired = None
    diagnostics_dir = None
    # Only the warm-up is instrumented, so the timed runs stay comparable with
    # earlier records. The coordinator reads and sanitizes the private sidecar.
    sidecar = args.artifacts / diagnostics.WARMUP_SIDECAR.format(engine=args.engine)
    redis_config = (json.loads((args.private / "connection.json").read_text())
                    if args.engine == "redis" else {})
    arrow_scan = uses_arrow_scan(redis_config)
    try:
        conn, provenance = connect_engine(args)
        provenance["process_cpu_affinity"] = sorted(os.sched_getaffinity(0)) if hasattr(os, "sched_getaffinity") else None
        memory_file = Path('/sys/fs/cgroup/memory.max')
        provenance["client_cgroup_memory_max_bytes"] = cgroup_limit(memory_file) if memory_file.exists() else None
        status["provenance"] = provenance
        attached = getattr(args, "duckdb_adbc_diagnostics", None) if args.engine == "duckdb_adbc" else None
        diagnostics_dir = attached.get("dir") if attached else None
        aids = attached.get("aids", {}) if attached else {}
        if diagnostics_dir is not None:
            status["duckdb_adbc_execution_diagnostics"] = {"scope": "warm-up and timed runs", "runs": []}
            if aids:
                status["duckdb_adbc_execution_aids"] = diagnostics.aids_record(aids)
            if attached.get("aids_rejected"):
                status["duckdb_adbc_execution_aids_error"] = attached["aids_rejected"]
        elif attached:
            status["duckdb_adbc_execution_diagnostics_unavailable"] = (
                "rejected by the driver at ATTACH: " + attached["rejected"])
        if args.engine == "redis":
            aids = diagnostics.execution_aids(args.private, args.suite, args.query, args.engine)
        sql = (args.output / args.suite / "queries" / f"{args.query}.sql").read_text()
        if args.engine in ("postgresql", "clickhouse"):
            from comparison_adapters import query_sql
            sql = query_sql(args, sql)
        for repeat in range(4):
            status["phase"] = "execute"
            status["repeat"] = repeat
            atomic_json(path, status)
            timer = None
            deadline_fired = threading.Event()
            if args.engine != "redis":
                def interrupt_statement():
                    deadline_fired.set()
                    conn.interrupt()
                timer = threading.Timer(60, interrupt_statement)
                timer.start()
            try:
                start = time.perf_counter()
                if args.engine == "redis":
                    with conn.cursor() as cur:
                        if arrow_scan:
                            cur.adbc_statement.set_options(**{
                                "adbc.redis.scan_transport": "arrow",
                                "adbc.redis.aggregate_pushdown": redis_config.get("arrow_aggregate_pushdown", "none"),
                                "adbc.redis.stream_results": "false",
                            })
                            if redis_config.get("arrow_compute"):
                                cur.adbc_statement.set_options(**{"adbc.redis.arrow_compute": "true"})
                            start = time.perf_counter()
                        elif repeat == 0:
                            try:
                                cur.adbc_statement.set_options(**{diagnostics.OPTION: str(sidecar)})
                            except Exception as exc:  # an older driver: run without diagnostics
                                status["redis_execution_diagnostics_error"] = safe_error(str(exc))[:200]
                            else:
                                if aids:  # the warm-up's stage history and heap profiles (#760)
                                    try:
                                        cur.adbc_statement.set_options(**aids)
                                        status["redis_execution_aids"] = diagnostics.aids_record(aids)
                                    except Exception as exc:  # a driver before #760
                                        status["redis_execution_aids_error"] = safe_error(str(exc))[:200]
                        cur.execute(sql)
                        description = cur.description
                        columns = len(description)
                        data = cur.fetchall()
                        if arrow_scan:
                            seconds = time.perf_counter() - start
                            proof = json.loads(cur.adbc_statement.get_option("adbc.redis.arrow_scan_metrics"))
                else:
                    data = conn.execute(sql).fetchall()
                    description = conn.description
                    columns = len(description)
                if not arrow_scan:
                    seconds = time.perf_counter() - start
            finally:
                if timer:
                    timer.cancel()
                    timer.join()
            # The timer may fire as fetchall returns. Do not admit that sample
            # as successful just because the engine returned without raising.
            if deadline_fired.is_set():
                raise TimeoutError("60-second statement deadline exceeded: DuckDB interrupt timer fired")
            if arrow_scan:
                keys = ("hmget_pages", "hgetall_pages", "rows", "ipc_bytes", "request_ns", "decode_ns")
                if any(type(proof.get(key)) is not int or proof[key] < 0 for key in keys):
                    raise ValueError("invalid Arrow scan metrics")
                compute_keys = ("compute_pages", "compute_input_rows", "compute_rows",
                                "compute_projection_pages", "compute_filter_pages", "compute_reduction_pages",
                                "compute_join_pages")
                if redis_config.get("arrow_compute") and any(key not in proof for key in compute_keys):
                    raise ValueError("missing Arrow module compute metrics")
                performance_keys = ("wire_batches", "columnar_pages", "compute_fixed_pages", "compute_grouped_pages",
                                    "scalar_cohort_scans", "scalar_cohort_members", "cte_union_pushes",
                                    "cte_derived_union_distinct_pushes",
                                    "shared_union_distincts",
                                    "projected_union_operand_arms", "projected_union_operand_tuples",
                                    "compute_directory_ns", "compute_merge_ns", "compute_bulk_pages",
                                    "compute_directory_scans", "compute_hashfilter_pages", "compute_semijoin_pages",
                                    "cohort_source_ns", "cohort_eval_ns", "managed_segment_pages",
                                    "managed_star_plans", "managed_star_join_plans", "managed_star_pages", "managed_cte_set_branches",
                                    "compact_joined_set_arms",
                                    "managed_cte_avg_branches", "managed_cte_fused_hits",
                                    "star_range_index_scans", "parallel_snowflake_candidate_chunks", "star_range_demands", "shard_cursor_pages",
                                    "shard_candidate_windows", "managed_cohort_pages", "columnar_join_input_rows",
                                    "snapshot_candidate_window_reads", "small_join_complete_candidate_reads",
                                    "small_join_complete_candidate_hits",
                                    "managed_star_join_pruned_pages", "compute_bitmap_pages", "segment_range_retained_groups",
                                    "managed_segment_parallel_batches", "cost_reoriented", "cost_index_preferred",
                                    "managed_cte_grouped_branches", "managed_table_join_plans", "managed_table_join_pipelines",
                                    "managed_table_join_deep_pipelines", "managed_table_join_probe_requests",
                                    "managed_table_join_build_pages", "managed_table_join_probe_pages",
                                    "managed_table_join_build_bitmap_plans", "managed_table_join_build_bitmap_keys",
                                    "managed_table_join_build_bitmap_bytes",
                                    "managed_table_join_pruned_pages", "managed_multi_join_plans", "managed_multi_join_attempts",
                                    "managed_preaggregated_join_rows", "columnar_join_probe_rows", "columnar_typed_join_key_lookups", "snowflake_pruned_join_selections", "reused_grouped_join", "preaggregated_left_join",
                                    "managed_join_memo_hits", "managed_join_index_pages",
                                    "projected_distinct_anti_groups", "compact_projected_distinct_anti_plans",
                                    "managed_join_drop_attempts", "managed_join_drop_released",
                                    "managed_join_drop_absent", "managed_join_drop_errors",
                                    "managed_join_index_skipped", "managed_join_parallel_batches",
                                    "managed_left_count_pages",
                                    "projected_snowflake_key_pages", "projected_snowflake_key_rows",
                                    "snowflake_range_demands", "snowflake_date_sideways_demands", "snowflake_cross_key_lookups", "snowflake_cross_key_build_rows",
                                    "segment_range_count_pages", "segment_range_count_rows", "segment_range_count_retained_rows",
                                    "segment_range_count_reply_bytes", "segment_range_count_inputs", "segment_range_count_probes",
                                    "segment_left_pair_count_probes",
                                    "snowflake_dimension_bounds",
                                    "streamed_join_empty_fact_keys",
                                    "managed_join_text_build_dictionaries",
                                    "managed_join_text_probe_dictionaries", "managed_expanded_join_plans",
                                    "managed_joined_union_arms", "managed_joined_union_four_sum_arms",
                                    "managed_joined_union_wide_group_arms",
                                    "outer_leaf_demands", "outer_leaf_fact_rows", "outer_leaf_candidate_rows",
                                    "managed_local_integer_or_plans", "managed_local_integer_or_groups",
                                    "filtered_tail_count_plans", "filtered_tail_count_partials", "filtered_tail_count_groups",
                                    "shared_cte_rank_neighbor_plans", "shared_cte_rank_neighbor_input_rows",
                                    "shared_cte_rank_neighbor_output_rows",
                                    "managed_mixed_where_plans", "managed_mixed_where_groups", "managed_mixed_where_leaves",
                                    "managed_mixed_where_prefix_plans",
                                    "managed_identical_rank_memberships", "managed_nonnull_prefix_rollups",
                                    "managed_nonnull_prefix_rollup_excluded_groups",
                                    "managed_third_key_join_plans", "managed_third_key_join_tuples", "managed_third_key_join_matched_rows",
                                    "managed_third_key_native_equality_plans",
                                    "managed_table_join_build_pruned_pages", "early_empty_joins", "prepared_snowflake_cap_skips", "prepared_snowflake_cap_hits",
                                    "typed_aggregate_residuals",
                                    "managed_decimal_cohort_scans", "managed_decimal_cohort_pages", "managed_decimal_cohort_lanes",
                                    "managed_grouped_membership_plans", "managed_grouped_membership_read", "managed_grouped_membership_kept",
                                    "window_order_reuse_partitions",
                                    "ordered_prefix_input_rows", "ordered_prefix_evaluated_rows", "ordered_prefix_partitions",
                                    "ordered_prefix_full_join_rows",
                                    "ordered_prefix_arm_sum_rows",
                                    "window_radix_sort_partitions",
                                    "segment_prefix_aggregate_pages", "segment_prefix_aggregate_waves", "segment_prefix_aggregate_rows",
                                    "segment_prefix_key_plans", "segment_prefix_key_pages", "segment_prefix_key_rows",
                                    "segment_prefix_key_matches", "segment_prefix_key_reply_bytes",
                                    "segment_prefix_anti_aggregate_pages",
                                    "window_fixed_width_sort_partitions", "window_peer_layout_skipped_rows",
                                    "window_integer_partition_rows",
                                    "compact_fixed_window_batches", "compact_fixed_window_rows", "compact_fixed_window_wide_sums",
                                    "window_running_extrema_rows",
                                    "window_prefix_aggregate_rows", "window_compact_sum_rows", "window_shared_frame_rows",
                                    "window_partition_decimal_average_rows", "window_partition_decimal_average_results",
                                    "positional_full_join_rows", "positional_select_rows",
                                    "positional_decimal_ratio_plans", "positional_decimal_ratio_accepted",
                                    "positional_decimal_ratio_rejected", "positional_decimal_ratio_fallbacks",
                                    "positional_decimal_topk_plans", "positional_decimal_topk_input_rows",
                                    "positional_decimal_topk_retained_rows",
                                    "fixed_width_full_join_rows", "fixed_width_materialized_join_rows",
                                    "fixed_width_triple_materialized_join_plans",
                                    "dense_join_build_rows", "disjoint_join_inputs",
                                    "managed_join_group_memo_hits", "managed_join_early_probes", "managed_join_text_any_plans",
                                    "managed_join_sparse_membership_skips",
                                    "compact_item_having_plans", "compact_item_having_pairs",
                                    "managed_singleton_cross_plans",
                                    "managed_join_anti_plans",
                                    "managed_compact_anti_group_plans",
                                    "managed_compact_text_join_count_plans", "managed_compact_text_join_count_groups",
                                    "segment_semijoin_keyset_pages", "segment_semijoin_keyset_bytes",
                                    "segment_semijoin_reused_pages", "segment_semijoin_positional_pages",
                                    "segment_semijoin_hash_filtered_rows",
                                    "managed_weighted_join_rows", "managed_weighted_projected_join_rows",
                                    "managed_derived_join_plans", "managed_v4_join_plans", "deferred_union_two_dimension_orders",
                                    "native_grouped_decimal_sum_plans", "native_grouped_decimal_sum_partials",
                                    "native_grouped_decimal_sum_groups", "fixed_partial_group_memo_hits",
                                    "native_grouped_decimal_anchor_lookups", "native_grouped_decimal_anchor_spill_buckets",
                                    "native_grouped_decimal_anchor_fallbacks",
                                    "native_grouped_decimal_topk_plans", "native_grouped_decimal_topk_inputs",
                                    "native_grouped_decimal_topk_rows",
                                    "native_typed_sum_merge_plans", "native_typed_sum_merge_groups", "native_typed_sum_reductions_shared",
                                    "native_typed_sum_finish_plans", "native_typed_sum_finish_rows",
                                    "managed_integer_range_group_plans",
                                    "managed_outer_fact_fixed_sums",
                                    "managed_candidate_key_count_joins", "managed_candidate_key_count_keys",
                                    "weighted_average_rollup_plans", "weighted_average_rollup_keys",
                                    "weighted_average_rollup_groups",
                                    "compact_full_join_typed_plans", "compact_full_join_typed_rows",
                                    "compact_full_join_set_rows", "compact_full_join_set_hits", "compact_full_join_hash_probes",
                                    "reused_grouped_derived", "compact_shared_decimal_plans", "compact_shared_decimal_groups",
                                    "managed_union_join_reduced_branches", "managed_join_expression_plans",
                                    "joined_scalar_minimum_rows", "joined_scalar_minimum_keys",
                                    "managed_join_column_comparisons", "managed_join_conditional_sums",
                                    "managed_join_predicate_pruned_pages", "managed_window_join_plans", "managed_window_join_groups",
                                    "segment_semijoin_witness_pages", "segment_semijoin_witness_bytes",
                                    "segment_witness_outer_groups", "segment_witness_outer_rows",
                                    "compact_witness_count_rows",
                                    "native_witness_join_plans", "native_witness_join_pages", "native_witness_join_partial_groups",
                                    "native_witness_join_pruned_rows", "native_witness_join_state_bytes",
                                    "native_witness_join_build_ns", "native_witness_join_dense_cells",
                                    "segment_semijoin_witness_pages_pruned",
                                    "segment_semijoin_witness_request_key_bytes",
                                    "segment_semijoin_witness_waves", "segment_semijoin_witness_streamed_replies",
                                    "segment_semijoin_witness_cursor_hits",
                                    "segment_semijoin_witness_compact_replies",
                                    "managed_v10_join_plans", "managed_join_date_sets", "lowered_date_memberships") + compute_keys
                if any(key in proof and (type(proof[key]) is not int or proof[key] < 0)
                       for key in performance_keys):
                    raise ValueError("invalid Arrow scan performance metrics")
                status.setdefault("redis_arrow_scans", []).append({
                    "repeat": repeat, "command": "ARROW.HMGET", "pages": proof["hmget_pages"],
                    **{key: proof[key] for key in keys if key != "hmget_pages"},
                    **{key: proof[key] for key in performance_keys if key in proof}})
            if diagnostics_dir is not None:
                status["duckdb_adbc_execution_diagnostics"]["runs"].append(
                    {"repeat": repeat, **diagnostics.collect_run(diagnostics_dir, repeat)})
            for key in ("redis_execution_aids", "duckdb_adbc_execution_aids"):
                if status.get(key, {}).get("heap_profiles"):
                    status[key]["heap_profile_files"] = diagnostics.heap_profile_count(aids)
            if repeat:
                status[f"{args.engine}_seconds"].append(seconds)
            else:
                status[f"{args.engine}_warmup_seconds"] = seconds
                status["columns"], status["rows"] = columns, len(data)
                names = [col[0] for col in description if isinstance(col, (tuple, list)) and col and isinstance(col[0], str)]
                if len(names) == columns:
                    status["column_names"] = names
            status["phase"] = "export"
            atomic_json(path, status)
            # Published with the next status write; the validator requires it.
            status.setdefault("artifacts", {})[str(repeat)] = dump_rows(
                args.artifacts / f"{args.engine}-{repeat}.pickle", columns, data)
            del data
        status[f"{args.engine}_median_seconds"] = statistics.median(status[f"{args.engine}_seconds"])
        status[f"{args.engine}_status"] = "executed"
    except Exception as exc:
        if deadline_fired is not None and deadline_fired.is_set():
            status[f"{args.engine}_status"] = "timeout"
            status[f"{args.engine}_timeout_cause"] = "duckdb_interrupt_timer"
            status[f"{args.engine}_timeout_seconds"] = 60
            status[f"{args.engine}_error"] = safe_error(f"60-second statement deadline exceeded: {exc}")
        else:
            status[f"{args.engine}_status"] = "error"
            status[f"{args.engine}_error"] = safe_error(str(exc))
    finally:
        try:
            if conn is not None:
                conn.close()
            # A run that failed or timed out still records the files it left.
            if diagnostics_dir is not None and any(Path(diagnostics_dir).glob("*.execution.json")):
                status["duckdb_adbc_execution_diagnostics"]["runs"].append(
                    {"repeat": status.get("repeat"), **diagnostics.collect_run(diagnostics_dir, status.get("repeat"))})
        except OSError:
            pass
        finally:
            atomic_json(path, status)


def recorded_digest(artifacts, engine, repeat, role="result"):
    """The size/SHA-256 the engine worker recorded while writing one artifact."""
    status, problem = read_status(artifacts / f"{engine}.json")
    entry = status.get("artifacts", {}).get(str(repeat)) if isinstance(status.get("artifacts"), dict) else None
    if (problem or not isinstance(entry, dict) or type(entry.get("bytes")) is not int
            or not isinstance(entry.get("sha256"), str) or len(entry["sha256"]) != 64):
        raise ArtifactError(f"{engine} worker status has no recorded digest for repeat {repeat}",
                            {"role": role, "file": f"{engine}-{repeat}.pickle"})
    return entry


def _validation_order_spec(args):
    """Resolve the query's top-level OrderSpec from exported SQL and reference column names."""
    output = getattr(args, "output", None)
    suite = getattr(args, "suite", None)
    query = getattr(args, "query", None)
    if output is None or not suite or not query:
        return None
    sql_path = Path(output) / suite / "queries" / f"{query}.sql"
    if not sql_path.is_file():
        return None
    ref_status, ref_problem = read_status(args.artifacts / "duckdb.json")
    columns = None
    if not ref_problem and isinstance(ref_status.get("column_names"), list):
        if all(isinstance(name, str) for name in ref_status["column_names"]):
            columns = ref_status["column_names"]
    return ordering.parse_order_spec(
        sql_path.read_text(),
        columns=columns,
        null_order=ordering.default_null_order(args.engine),
    )


def validation_worker(args):
    """Validate one engine's results against the reference.

    The result files cross processes through args.artifacts (the private
    profile). The sort/merge scratch never leaves this process, so it uses the
    coordinator's local args.scratch: on a macOS Docker Desktop bind mount, an
    unsynced scratch run reopened empty (TPC-DS SF1 Q72, SF 0.1 Q78).

    Emits the validation mode/scope in {engine}-validation.json on both pass and
    failure. A reference correction for this query and engine is recorded in the
    validation detail, with its cell count only after a complete pass."""
    from run import safe_error

    entry = reference_correction(getattr(args, "suite", None), getattr(args, "query", None),
                                 "redis" if args.engine == "postgresql" else args.engine)
    correction = _correction_fields(entry) if entry is not None else None
    spec = None
    receipt = {}
    try:
        spec = _validation_order_spec(args)
        receipt = ordering.validation_scope(spec, reason="no_sql_available" if spec is None else None)
        reference = recorded_digest(args.artifacts, "duckdb", 0, role="reference")
        for repeat in range(4):
            pass_receipt = {}
            cells = validate_files(args.artifacts / "duckdb-0.pickle",
                                   args.artifacts / f"{args.engine}-{repeat}.pickle", args.scratch,
                                   digests=(reference, recorded_digest(args.artifacts, args.engine, repeat)),
                                   correct=entry["correct"] if entry is not None else None,
                                   order=spec,
                                   receipt=pass_receipt)
            if spec is None:
                pass_receipt["reason"] = "no_sql_available"
            receipt = pass_receipt
    except Exception as exc:
        message = safe_error(str(exc))
        artifact = isinstance(exc, ArtifactError)
        mismatch = not artifact and (
            isinstance(exc, (ordering.OrderMismatchError, ordering.LimitBoundaryMismatchError))
            or "result mismatch" in message
            or "result ordering mismatch" in message
            or "result shape mismatch" in message
        )
        detail = {"status": "mismatch" if mismatch else "validation_failed", "error": message}
        if receipt:
            detail["validation"] = receipt
        if isinstance(exc, ordering.LimitBoundaryMismatchError):
            detail["limit_boundary_mismatch"] = True
        if artifact:
            detail["artifact"] = exc.detail
        if correction is not None:
            detail["reference_correction"] = correction
        atomic_json(args.artifacts / f"{args.engine}-validation.json", detail)
        return 1
    detail = {"status": "ok", "validation": receipt}
    if correction is not None:
        # Every pass reads the same digest-verified reference, so the count is one pass's.
        detail["reference_correction"] = {**correction, "cells": cells}
    atomic_json(args.artifacts / f"{args.engine}-validation.json", detail)
    return 0


ARTIFACT_PROBLEM_FIELDS = ("role", "file", "objects_decoded", "decode_offset", "decode_error",
                           "bytes_consumed", "sha256_consumed", "zero_bytes_at_offset",
                           "first_zero_page_offset", "bytes_recorded", "sha256_recorded",
                           "bytes_read_back", "sha256_read_back")


def artifact_problem(detail):
    """Public, bounded copy of a validator's artifact diagnosis."""
    from run import safe_error

    value = detail.get("artifact")
    if not isinstance(value, dict):
        return None
    problem = {}
    for key in ARTIFACT_PROBLEM_FIELDS:
        item = value.get(key)
        if type(item) is int:
            problem[key] = item
        elif isinstance(item, str):
            problem[key] = safe_error(item)[:200]
    return problem


def _failure_folder(private, suite, query, engine):
    """A new mode-0700 folder under the private profile's failed-artifacts/."""
    root = private / "failed-artifacts"
    root.mkdir(mode=0o700, exist_ok=True)
    stamp = time.strftime("%Y%m%dT%H%M%SZ", time.gmtime())
    return Path(tempfile.mkdtemp(prefix=f"{suite}-q{query}-{engine}-{stamp}-", dir=root))


# A failed worker keeps at most this many bytes from each end of its stderr. A
# Go runtime fatal error prints its cause and the failing goroutine first.
STDERR_KEEP_BYTES = 512 * 1024


def retain_worker_stderr(private, source, suite, query, engine):
    """Keep a failed engine worker's stderr privately; return its record entry.

    Stderr can echo SQL literals, so only the file's name and sizes reach the
    record. Output beyond twice STDERR_KEEP_BYTES keeps its head and tail with
    the omitted byte count between them."""
    try:
        size = source.stat().st_size
    except FileNotFoundError:
        return {"bytes": 0}
    if size == 0:
        return {"bytes": 0}
    target = _failure_folder(private, suite, query, engine) / f"{engine}-stderr.log"
    with source.open("rb") as src, target.open("wb") as dst:
        if size <= 2 * STDERR_KEEP_BYTES:
            shutil.copyfileobj(src, dst)
            kept = size
        else:
            dst.write(src.read(STDERR_KEEP_BYTES))
            dst.write(f"\n[... {size - 2 * STDERR_KEEP_BYTES} bytes omitted ...]\n".encode())
            src.seek(size - STDERR_KEEP_BYTES)
            dst.write(src.read(STDERR_KEEP_BYTES))
            kept = 2 * STDERR_KEEP_BYTES
    return {"retained": f"failed-artifacts/{target.parent.name}/{target.name}", "bytes": size, "kept_bytes": kept}


def retain_artifacts(private, artifacts, suite, query, engine):
    """Keep a failed validation's inputs; the per-query directory is removed.

    Engine files move; the shared DuckDB reference is copied because later
    engines still validate against it. The result stays in the private profile
    (mode 0700) and is named relative to it, never by absolute path."""
    target = _failure_folder(private, suite, query, engine)
    for name in ("duckdb.json", "duckdb-0.pickle"):
        if (artifacts / name).exists():
            shutil.copy2(artifacts / name, target / name)
    # The raw diagnostics sidecar keeps the plan's literals; it stays private.
    moved = [f"{engine}.json", f"{engine}-validation.json", diagnostics.WARMUP_SIDECAR.format(engine=engine)]
    if engine == "duckdb_adbc":
        moved.append(diagnostics.DUCKDB_ADBC_DIRECTORY)  # the opt-in driver files, by run
    moved += sorted(p.name for p in artifacts.glob(f"{engine}-*.pickle") if p.name != "duckdb-0.pickle")
    for name in moved:
        if (artifacts / name).exists():
            os.replace(artifacts / name, target / name)
    return f"failed-artifacts/{target.name}"


def oom_kills():
    try:
        values = dict(line.split() for line in Path('/sys/fs/cgroup/memory.events').read_text().splitlines())
        return int(values['oom_kill'])
    except FileNotFoundError:
        return None


def leaf_label(*parts):
    return "-".join("".join(c if c.isalnum() else "_" for c in str(part)) for part in parts)


def run_query(args, runner=None):
    """The parent imports neither engine; waiting for exit releases native caches."""
    from flex_compaction import flex_profile
    from run import emit, safe_error

    runner = runner or subprocess.run
    folder = args.output / args.suite
    existing = folder / "queries.jsonl"
    # One output folder is one pass: these queries ran before this one, in order.
    queries_before = []
    if existing.exists():
        for line in existing.read_text().splitlines():
            previous = json.loads(line)
            if "engine_isolation" not in previous:
                raise ValueError("use a new output directory; historical shared-worker results must remain separate")
            if previous["query"] == args.query:
                raise ValueError("query already recorded; use a new output directory for a rerun")
            queries_before.append(previous["query"])
    checkpoint = folder / f"checkpoint-{args.query}.json"
    engines = ["duckdb"] if args.duckdb_only else ["duckdb", "redis"]
    if args.include_duckdb_adbc:
        engines.append("duckdb_adbc")
    engines.extend(e for e in ("postgresql", "clickhouse") if getattr(args, "include_" + e, False))
    record = {"suite": args.suite, "query": args.query,
              "engine_isolation": "sequential fresh processes; separate disk-backed validation",
              "pass_order": {"position": len(queries_before) + 1, "queries_before": queries_before,
                             "engines": list(engines)}}
    if getattr(args, "flex_compaction", None) is not None:
        # The Flex compaction state checked just before this query (run.py).
        record["flex_index_compaction"] = args.flex_compaction
    flex = not args.duckdb_only and flex_profile(args.private)
    diagnostics.tier_sampler(args.private)  # reject a malformed sampler option before any engine runs
    diagnostics.execution_aids(args.private, args.suite, args.query, "redis")  # and malformed aids (#760)
    memory = worker_memory(args.private)
    # Result files cross processes in the private profile. The validator's own
    # sort/merge scratch goes to the client's local temporary storage (TMPDIR,
    # else /tmp), removed here even if the validator is killed.
    with (tempfile.TemporaryDirectory(prefix="query-", dir=args.private) as tmp,
          tempfile.TemporaryDirectory(prefix="olap-validate-") as local):
        artifacts, scratch = Path(tmp), Path(local)
        record["validation_scratch_filesystem"] = (
            "same" if os.stat(scratch).st_dev == os.stat(artifacts).st_dev else "separate")
        base = [sys.executable, "-u", str(Path(__file__).with_name("run.py")), args.suite,
                "--private", str(args.private), "--output", str(args.output),
                "--query", args.query, "--artifacts", str(artifacts)]
        if getattr(args, "scale_factor", None) is not None:
            # The DuckDB worker opens the source of this scale (run.source_path).
            from run import scale_label
            base += ["--scale-factor", scale_label(args.scale_factor)]
        for engine in engines:
            if flex and engine != "duckdb":
                # The server's RAM/flash object split, sampled just before timing.
                record[f"{engine}_flex_tiers_before"] = diagnostics.flex_tiers(args.private)
            record.update(active_engine=engine, active_phase="engine")
            atomic_json(checkpoint, record)
            before, started = oom_kills(), time.perf_counter()
            failure = None
            returncode = None
            # Private, inside the per-query folder; kept only if the worker fails (#755).
            stderr_path = artifacts / f"{engine}-stderr.log"
            with worker_leaf(memory, leaf_label(args.query, engine)) as leaf, stderr_path.open("wb") as stderr:
                try:
                    child = runner(leaf.wrap(base + ["--phase", "engine", "--engine", engine]), timeout=270,
                                   stdout=subprocess.DEVNULL, stderr=stderr)
                    returncode = child.returncode
                    if child.returncode:
                        failure = f"{engine} worker exited with code {child.returncode}"
                except subprocess.TimeoutExpired:
                    failure = f"{engine} worker exceeded 270-second process limit"
            path = artifacts / f"{engine}.json"
            status, status_problem = read_status(path)
            for key, value in status.items():
                if key.startswith(engine + "_"):
                    record[key] = value
            if status.get("artifacts"):
                record[f"{engine}_result_artifacts"] = status["artifacts"]
            record[f"{engine}_worker"] = {k: status[k] for k in ["pid", "phase", "repeat", "provenance"] if k in status}
            record[f"{engine}_worker"].update(engine=engine, returncode=returncode,
                                              status_artifact=status_problem or "ok")
            # If the last status cannot be read, preserve the known coordinator
            # phase without inventing a finer setup/execute/export stage.
            record[f"{engine}_worker"].setdefault("phase", record["active_phase"])
            record[f"{engine}_worker"]["wall_seconds"] = time.perf_counter() - started
            after = oom_kills()
            if before is not None and after is not None:
                record[f"{engine}_worker"]["oom_kills_delta"] = after - before
            record[f"{engine}_worker"]["memory"] = leaf.detail
            if engine == "redis":
                # Whatever the outcome: a killed worker leaves the driver's last sample.
                sidecar, problem = read_status(artifacts / diagnostics.WARMUP_SIDECAR.format(engine=engine))
                if problem != "missing":
                    record["redis_warmup_execution_diagnostics"] = (
                        {"unreadable": problem} if problem else diagnostics.sanitize(sidecar))
            elif (engine == "duckdb_adbc" and "duckdb_adbc_execution_diagnostics" not in record
                  and "duckdb_adbc_execution_diagnostics_unavailable" not in record):
                # Opted in, but no worker status carried them (for example, a crash before ATTACH).
                record["duckdb_adbc_execution_diagnostics_unavailable"] = (
                    "not recorded: the worker returned no diagnostics"
                    if duckdb_adbc_execution_diagnostics(args.private) else diagnostics.DUCKDB_ADBC_UNAVAILABLE)
            if failure:
                record[f"{engine}_status"] = "worker_failed"
                record[f"{engine}_error"] = failure
            elif status_problem:
                record[f"{engine}_status"] = "worker_failed"
                record[f"{engine}_error"] = f"{engine} worker returned with {status_problem} status artifact"
            elif record.get(f"{engine}_status") == "executed":
                record["active_phase"] = "validation"
                atomic_json(checkpoint, record)
                try:
                    with worker_leaf(memory, leaf_label(args.query, engine, "validate")) as check_leaf:
                        if memory is not None:
                            record[f"{engine}_validation_memory"] = check_leaf.detail
                        check = runner(check_leaf.wrap(base + ["--scratch", str(scratch),
                                                               "--phase", "validate", "--engine", engine]),
                                       timeout=120, capture_output=True, text=True)
                    if check.returncode:
                        detail_path = artifacts / f"{engine}-validation.json"
                        detail, detail_problem = read_status(detail_path)
                        if (detail_problem or detail.get("status") not in ("mismatch", "validation_failed")
                                or not isinstance(detail.get("error"), str)):
                            detail = {"status": "validation_failed",
                                      "error": f"validator exited with code {check.returncode}; {detail_problem or 'invalid'} status artifact"}
                        record[f"{engine}_status"] = detail["status"]
                        record[f"{engine}_error"] = safe_error(detail["error"])
                        problem = artifact_problem(detail)
                        if problem:
                            record[f"{engine}_artifact_problem"] = problem
                    else:
                        record[f"{engine}_status"] = "ok"
                        record[f"{engine}_validated_executions"] = 4
                        detail, _ = read_status(artifacts / f"{engine}-validation.json")
                    validation = ordering.validation_record(detail)
                    if validation is not None:
                        record[f"{engine}_validation"] = validation
                    correction = reference_correction_record(detail)
                    if correction is not None:
                        record[f"{engine}_reference_correction"] = correction
                except subprocess.TimeoutExpired:
                    record[f"{engine}_status"] = "validation_failed"
                    record[f"{engine}_error"] = "validator exceeded 120-second process limit"
                if record[f"{engine}_status"] != "ok":
                    try:
                        record[f"{engine}_retained_artifacts"] = retain_artifacts(
                            args.private, artifacts, args.suite, args.query, engine)
                    except OSError as exc:
                        record[f"{engine}_retention_error"] = f"{type(exc).__name__}: {exc.strerror or 'retention failed'}"
            elif f"{engine}_status" not in record:
                record[f"{engine}_status"] = "worker_failed"
                record[f"{engine}_error"] = "worker returned without a status artifact"
            if record.get(f"{engine}_status") == "worker_failed":
                try:
                    record[f"{engine}_worker"]["stderr"] = retain_worker_stderr(
                        args.private, stderr_path, args.suite, args.query, engine)
                except OSError as exc:
                    record[f"{engine}_worker"]["stderr"] = {
                        "retention_error": f"{type(exc).__name__}: {exc.strerror or 'retention failed'}"}
            stderr_path.unlink(missing_ok=True)
            if engine == "duckdb":
                record.update({k: status[k] for k in ["columns", "rows"] if k in status})
            if record.get(f"{engine}_status") == "ok" and engine != "duckdb":
                record[f"{engine}_over_duckdb"] = record[f"{engine}_median_seconds"] / record["duckdb_median_seconds"]
            atomic_json(checkpoint, record)
            # Keep only the reference warm-up after validation. Redis never
            # imports/loads it; the validator runs after the engine has exited.
            for artifact in artifacts.glob(f"{engine}-*.pickle"):
                if artifact.name != "duckdb-0.pickle":
                    artifact.unlink()
            if engine == "duckdb" and record.get("duckdb_status") != "ok":
                for skipped in engines[1:]:
                    record[f"{skipped}_status"] = "not_run_no_reference"
                break
    record.pop("active_engine", None)
    record.pop("active_phase", None)
    emit(folder / "queries.jsonl", record)
    checkpoint.unlink(missing_ok=True)
    return record
