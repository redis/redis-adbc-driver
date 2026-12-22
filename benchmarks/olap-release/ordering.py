"""Top-level SQL ORDER BY / LIMIT validation for OLAP benchmark results.

Pure-stdlib implementation used by both the in-memory comparator (run.py) and
the isolated disk-backed validator (isolation.py).

Rules:
- Queries without a top-level ORDER BY keep row-multiset validation.
- Queries with a top-level ORDER BY validate order across distinct sort-key
  groups (respecting ASC/DESC and NULLS FIRST/LAST) while allowing arbitrary
  row order within true peer groups.
- Unprojected sort expressions are handled explicitly: only the leading
  resolvable prefix of ORDER BY keys is order-validated; a leading unprojected
  key falls back explicitly to multiset validation and records that scope.
- LIMIT ties are handled explicitly: a reached LIMIT validates exact boundary
  matches by default (rejecting unverified differing boundary rows with an
  explicit LIMIT-boundary mismatch diagnosis), or validates against an explicit
  boundary_peers tie pool when supplied.
"""

from collections import Counter
from dataclasses import dataclass
import datetime
from decimal import Decimal, InvalidOperation
import math


ORDERING_VALIDATION_SCOPE = (
    "top-level ORDER BY distinct sort-key groups (direction and NULL placement) "
    "with peer-group multiset comparison; multiset for queries without top-level "
    "ORDER BY; per-query scope recorded in queries.jsonl"
)

REL_TOL = 1e-7
ABS_TOL = 1e-6

# Engine default NULL ordering when NULLS FIRST / NULLS LAST is omitted.
# PostgreSQL and the Redis ADBC driver use ASC -> NULLS LAST, DESC -> NULLS FIRST.
# DuckDB and ClickHouse default to NULLS LAST for both ASC and DESC.
_DUCKDB_NULL_ORDER_ENGINES = frozenset(("duckdb", "duckdb_adbc", "clickhouse"))
_POSTGRES_NULL_ORDER_ENGINES = frozenset(("redis", "postgresql"))


def default_null_order(engine=None):
    """Return 'postgres' or 'duckdb' for an engine's omitted-NULLS ordering."""
    if engine in _DUCKDB_NULL_ORDER_ENGINES:
        return "duckdb"
    if engine is None or engine in _POSTGRES_NULL_ORDER_ENGINES:
        return "postgres"
    raise ValueError(f"unknown engine for null_order: {engine!r}")


class OrderMismatchError(ValueError):
    """Distinct sort-key ordering or NULL placement violated the SQL ORDER BY."""

    def __init__(self, message, *, key_index=None, row_index=None):
        super().__init__(message)
        self.key_index = key_index
        self.row_index = row_index


class LimitBoundaryMismatchError(ValueError):
    """Rows strictly before the LIMIT cutoff matched, but boundary tie rows differed."""


def cell(value):
    """Normalize a result cell into a comparable (type_tag, value) tuple."""
    if value is None:
        return (0, "")
    if isinstance(value, bool):
        return (4, value)
    if isinstance(value, (int, float, Decimal)):
        dec = Decimal(str(value))
        if dec.is_nan():
            return (5, "NaN")
        return (1, dec)
    if isinstance(value, (datetime.date, datetime.datetime)):
        return (2, value.isoformat())
    return (3, str(value))


def equal_cells(a, b):
    """Compare two normalized rows with numeric tolerance (1e-7 rel, 1e-6 abs)."""
    if len(a) != len(b):
        return False
    for x, y in zip(a, b):
        if x[0] != y[0]:
            return False
        if x[0] == 1:
            if not math.isclose(x[1], y[1], rel_tol=REL_TOL, abs_tol=ABS_TOL):
                return False
        elif x != y:
            return False
    return True


def _compare_values(a, b, desc, nulls_first):
    """Exact comparison of two normalized cells under (desc, nulls_first).

    Returns -1 if a precedes b, 0 if equal, +1 if a follows b.
    """
    if a[0] == 0 and b[0] == 0:
        return 0
    if a[0] == 0:
        return -1 if nulls_first else 1
    if b[0] == 0:
        return 1 if nulls_first else -1
    if a[0] != b[0]:
        cmp = -1 if a[0] < b[0] else 1
        return -cmp if desc else cmp
    if a[1] == b[1]:
        return 0
    cmp = -1 if a[1] < b[1] else 1
    return -cmp if desc else cmp


def compare_key_cell(a, b, desc, nulls_first, *, allow_tolerance=False):
    """Compare two normalized sort-key cells, optionally with numeric tolerance."""
    if a[0] == 1 and b[0] == 1 and allow_tolerance:
        if math.isclose(a[1], b[1], rel_tol=REL_TOL, abs_tol=ABS_TOL):
            return 0
    return _compare_values(a, b, desc, nulls_first)


def _cells_close(a, b):
    return a[0] == 1 and b[0] == 1 and math.isclose(a[1], b[1], rel_tol=REL_TOL, abs_tol=ABS_TOL)


@dataclass(frozen=True)
class OrderKey:
    """One resolved top-level ORDER BY key computable from an output row."""

    source: str
    desc: bool = False
    nulls_first: object = None  # None = engine default, True = NULLS FIRST, False = NULLS LAST
    index: object = None        # int column index for direct projections
    evaluator: object = None    # callable(row) -> raw value for projected expressions
    kind: str = "column"        # "column" or "expression"

    def effective_nulls_first(self, null_order="postgres"):
        if self.nulls_first is not None:
            return bool(self.nulls_first)
        if null_order == "duckdb":
            return False
        if null_order == "postgres":
            return bool(self.desc)
        raise ValueError(f"unknown null_order: {null_order!r}")

    def extract(self, row):
        if self.evaluator is not None:
            return self.evaluator(row)
        if self.index < 0 or self.index >= len(row):
            raise ValueError("result shape mismatch against DuckDB warm-up")
        return row[self.index]


@dataclass(frozen=True)
class OrderSpec:
    """Ordering and LIMIT contract for a query's top-level result."""

    has_order_by: bool
    keys: tuple = ()
    total_order_keys: int = 0
    unprojected_keys: tuple = ()
    limit: object = None
    offset: object = None
    null_order: str = "postgres"

    @property
    def validates_order(self):
        return bool(self.has_order_by and self.keys)

    def with_null_order(self, null_order):
        if null_order == self.null_order:
            return self
        return OrderSpec(
            has_order_by=self.has_order_by,
            keys=self.keys,
            total_order_keys=self.total_order_keys,
            unprojected_keys=self.unprojected_keys,
            limit=self.limit,
            offset=self.offset,
            null_order=null_order,
        )


def validation_scope(spec, *, row_count=None, boundary_tie_pool=False, reason=None):
    """Build a public-safe receipt describing what was validated (no SQL literals)."""
    if spec is None:
        receipt = {"mode": "multiset"}
        if reason is not None:
            receipt["reason"] = reason
        return receipt

    if not spec.has_order_by:
        mode = "multiset"
        scope_reason = reason or "no_top_level_order_by"
    elif not spec.keys:
        mode = "multiset"
        scope_reason = reason or "unprojected_leading_order_key"
    elif len(spec.keys) < spec.total_order_keys:
        mode = "ordered_prefix_peers"
        scope_reason = reason
    else:
        mode = "ordered_peers"
        scope_reason = reason

    receipt = {
        "mode": mode,
        "has_order_by": bool(spec.has_order_by),
        "total_order_keys": int(spec.total_order_keys),
        "resolved_order_keys": len(spec.keys),
        "unprojected_order_keys": max(0, int(spec.total_order_keys) - len(spec.keys)),
    }
    if spec.validates_order:
        receipt["null_order"] = spec.null_order
    if scope_reason is not None:
        receipt["reason"] = scope_reason
    if spec.limit is not None:
        receipt["limit"] = int(spec.limit)
        if row_count is not None:
            reached = row_count >= spec.limit
            receipt["limit_reached"] = reached
            if not reached:
                receipt["limit_tie_handling"] = "not_reached"
            elif not spec.validates_order:
                receipt["limit_tie_handling"] = "unordered_limit"
            elif boundary_tie_pool:
                receipt["limit_tie_handling"] = "boundary_tie_pool"
            else:
                receipt["limit_tie_handling"] = "exact_boundary_match"
    return receipt


_VALID_MODES = frozenset(("multiset", "ordered_peers", "ordered_prefix_peers"))
_VALID_NULL_ORDERS = frozenset(("postgres", "duckdb"))
_VALID_REASONS = frozenset((
    "no_top_level_order_by",
    "unprojected_leading_order_key",
    "no_sql_available",
))
_VALID_LIMIT_HANDLING = frozenset((
    "not_reached",
    "exact_boundary_match",
    "boundary_tie_pool",
    "unordered_limit",
))


def validation_record(detail):
    """Public, validated copy of a validator's scope receipt for queries.jsonl."""
    value = detail.get("validation") if isinstance(detail, dict) else None
    if not isinstance(value, dict):
        return None
    mode = value.get("mode")
    if mode not in _VALID_MODES:
        return None
    record = {"mode": mode}
    if type(value.get("has_order_by")) is bool:
        record["has_order_by"] = value["has_order_by"]
    for int_key in ("total_order_keys", "resolved_order_keys", "unprojected_order_keys", "limit"):
        item = value.get(int_key)
        if type(item) is int and item >= 0:
            record[int_key] = item
    if value.get("null_order") in _VALID_NULL_ORDERS:
        record["null_order"] = value["null_order"]
    if value.get("reason") in _VALID_REASONS:
        record["reason"] = value["reason"]
    if type(value.get("limit_reached")) is bool:
        record["limit_reached"] = value["limit_reached"]
    if value.get("limit_tie_handling") in _VALID_LIMIT_HANDLING:
        record["limit_tie_handling"] = value["limit_tie_handling"]
    if detail.get("limit_boundary_mismatch") is True or value.get("limit_boundary_mismatch") is True:
        record["limit_boundary_mismatch"] = True
    return record


# ---------------------------------------------------------------------------
# Streaming order monotonicity tracker (O(1) memory)
# ---------------------------------------------------------------------------

class OrderTracker:
    """Stream-validate that rows obey OrderSpec across distinct sort-key groups.

    Uses O(1) memory so disk-backed validation can check millions of rows in a
    single pass before external sorting. Tracks running group anchors per key
    level so expression-recomputation tolerance cannot be abused via transitive
    drift across adjacent rows.
    """

    def __init__(self, spec):
        self.spec = spec
        self.keys = spec.keys
        self.nulls_first = tuple(k.effective_nulls_first(spec.null_order) for k in self.keys)
        self.anchor = None
        self.last_key = None
        self.rows_seen = 0

    def extract_key(self, row):
        return tuple(cell(k.extract(row)) for k in self.keys)

    def advance(self, row):
        key = self.extract_key(row)
        row_index = self.rows_seen
        self.rows_seen += 1
        if self.anchor is None:
            self.anchor = list(key)
            self.last_key = key
            return key
        for j, (order_key, nf) in enumerate(zip(self.keys, self.nulls_first)):
            cur = key[j]
            anc = self.anchor[j]
            cmp = _compare_values(anc, cur, order_key.desc, nf)
            if cmp < 0:
                # Strictly advanced in valid sort order at level j: new peer group.
                self.anchor[j:] = list(key[j:])
                self.last_key = key
                return key
            if cmp > 0:
                # Backward step at level j. Direct columns were sorted by the engine
                # itself so any backward step is a real ordering or NULL violation.
                # Computed expressions allow numeric tolerance without transitive drift.
                if order_key.kind == "expression" and _cells_close(anc, cur):
                    # Keep the tighter anchor bound and do not check inner keys because
                    # the two expression values may differ slightly within FP rounding.
                    self.last_key = key
                    return key
                direction = "DESC" if order_key.desc else "ASC"
                null_label = "NULLS FIRST" if nf else "NULLS LAST"
                raise OrderMismatchError(
                    f"result ordering mismatch against DuckDB warm-up at row {row_index}, "
                    f"ORDER BY key {j + 1} ({direction} {null_label})",
                    key_index=j,
                    row_index=row_index,
                )
        self.last_key = key
        return key


def compare_key_tuples(left_key, right_key, spec, *, allow_tolerance=True):
    """Compare two extracted sort-key tuples under spec. Returns -1, 0, or +1."""
    for order_key, left_cell, right_cell in zip(spec.keys, left_key, right_key):
        nf = order_key.effective_nulls_first(spec.null_order)
        cmp = compare_key_cell(left_cell, right_cell, order_key.desc, nf, allow_tolerance=allow_tolerance)
        if cmp != 0:
            return cmp
    return 0


# ---------------------------------------------------------------------------
# Pure-stdlib SQL lexer, top-level clause parser, and expression evaluator
# ---------------------------------------------------------------------------

_MULTI_OPS = ("<>", "!=", "<=", ">=", "||", "::")


def _tokenize(sql):
    """Tokenize SQL while stripping comments and tracking parenthesis depth.

    Each token is (start, end, depth, kind, text) where kind is one of:
    '(', ')', 'STR', 'QIDENT', 'NUM', 'WORD', 'SYM', 'COLREF'.
    """
    tokens = []
    depth = 0
    i, n = 0, len(sql)
    while i < n:
        ch = sql[i]
        if ch.isspace():
            i += 1
            continue
        if ch == "-" and i + 1 < n and sql[i + 1] == "-":
            i += 2
            while i < n and sql[i] != "\n":
                i += 1
            continue
        if ch == "/" and i + 1 < n and sql[i + 1] == "*":
            i += 2
            nest = 1
            while i < n and nest > 0:
                if sql[i:i + 2] == "/*":
                    nest += 1
                    i += 2
                elif sql[i:i + 2] == "*/":
                    nest -= 1
                    i += 2
                else:
                    i += 1
            continue
        if ch == "(":
            tokens.append((i, i + 1, depth, "(", "("))
            depth += 1
            i += 1
            continue
        if ch == ")":
            depth = max(0, depth - 1)
            tokens.append((i, i + 1, depth, ")", ")"))
            i += 1
            continue
        if ch in ("'", '"'):
            quote = ch
            j = i + 1
            while j < n:
                if sql[j] == quote:
                    if j + 1 < n and sql[j + 1] == quote:
                        j += 2
                    else:
                        j += 1
                        break
                else:
                    j += 1
            kind = "STR" if quote == "'" else "QIDENT"
            tokens.append((i, j, depth, kind, sql[i:j]))
            i = j
            continue
        if ch.isdigit() or (ch == "." and i + 1 < n and sql[i + 1].isdigit()):
            j = i
            has_dot = False
            while j < n and (sql[j].isdigit() or (sql[j] == "." and not has_dot)):
                if sql[j] == ".":
                    has_dot = True
                j += 1
            if j < n and sql[j] in ("e", "E"):
                k = j + 1
                if k < n and sql[k] in ("+", "-"):
                    k += 1
                if k < n and sql[k].isdigit():
                    while k < n and sql[k].isdigit():
                        k += 1
                    j = k
            tokens.append((i, j, depth, "NUM", sql[i:j]))
            i = j
            continue
        if ch.isalpha() or ch == "_":
            j = i + 1
            while j < n and (sql[j].isalnum() or sql[j] == "_"):
                j += 1
            tokens.append((i, j, depth, "WORD", sql[i:j]))
            i = j
            continue
        if i + 2 <= n and sql[i:i + 2] in _MULTI_OPS:
            tokens.append((i, i + 2, depth, "SYM", sql[i:i + 2]))
            i += 2
            continue
        tokens.append((i, i + 1, depth, "SYM", ch))
        i += 1
    return tokens


def _unquote_ident(token):
    kind, text = token[3], token[4]
    if kind == "QIDENT":
        return text[1:-1].replace('""', '"').lower()
    return text.lower()


def _unquote_str(text):
    return text[1:-1].replace("''", "'")


def _strip_outer_parens(tokens):
    """Strip matching outer parentheses enclosing the entire token slice."""
    while len(tokens) >= 2 and tokens[0][3] == "(" and tokens[-1][3] == ")":
        base = tokens[0][2]
        # Verify the opening '(' closes at the very last token.
        matched_end = False
        for idx in range(1, len(tokens)):
            if tokens[idx][3] == ")" and tokens[idx][2] == base:
                matched_end = (idx == len(tokens) - 1)
                break
        if not matched_end:
            break
        tokens = tokens[1:-1]
    return tokens


def _redepth(tokens):
    """Recompute token depth relative to 0 for a slice."""
    out = []
    depth = 0
    for start, end, _, kind, text in tokens:
        if kind == "(":
            out.append((start, end, depth, kind, text))
            depth += 1
        elif kind == ")":
            depth = max(0, depth - 1)
            out.append((start, end, depth, kind, text))
        else:
            out.append((start, end, depth, kind, text))
    return out


def _split_top_commas(tokens):
    """Split a token slice on depth-0 commas."""
    if not tokens:
        return []
    base = tokens[0][2]
    # Use minimum depth across slice to be resilient after slicing inside parens.
    base = min(t[2] for t in tokens)
    parts = []
    current = []
    for tok in tokens:
        if tok[2] == base and tok[3] == "SYM" and tok[4] == ",":
            if current:
                parts.append(current)
            current = []
        else:
            current.append(tok)
    if current:
        parts.append(current)
    return parts


def _canonical_tokens(tokens):
    """Canonical tuple of normalized token strings for structural comparison."""
    stripped = _strip_outer_parens(_redepth(tokens))
    out = []
    for _, _, _, kind, text in stripped:
        if kind == "STR":
            out.append(text)
        elif kind == "QIDENT":
            out.append(_unquote_ident((0, 0, 0, kind, text)))
        elif kind == "COLREF":
            out.append(text)
        else:
            out.append(text.lower())
    return tuple(out)


def _matching_paren_index(tokens, open_idx):
    """Return index of ')' matching '(' at open_idx, or None."""
    target_depth = tokens[open_idx][2]
    for idx in range(open_idx + 1, len(tokens)):
        if tokens[idx][3] == ")" and tokens[idx][2] == target_depth:
            return idx
    return None


_NON_ALIAS_KEYWORDS = frozenset((
    "ALL", "AND", "AS", "ASC", "BETWEEN", "BY", "CASE", "CROSS", "DESC",
    "DISTINCT", "ELSE", "END", "EXCEPT", "FALSE", "FETCH", "FOR", "FROM",
    "FULL", "GROUP", "HAVING", "IN", "INNER", "INTERSECT", "IS", "JOIN",
    "LEFT", "LIKE", "LIMIT", "NOT", "NULL", "NULLS", "OFFSET", "ON", "OR",
    "ORDER", "OUTER", "OVER", "RIGHT", "SELECT", "THEN", "TRUE", "UNION",
    "USING", "WHEN", "WHERE", "WINDOW", "WITH",
))


def _parse_select_item(tokens):
    """Return (expr_tokens, alias_or_none, unqualified_col_or_none, is_star)."""
    tokens = _redepth(tokens)
    if not tokens:
        return [], None, None, False
    if len(tokens) == 1 and tokens[0][4] == "*":
        return tokens, None, None, True
    if len(tokens) >= 2 and tokens[-1][4] == "*" and tokens[-2][4] == ".":
        return tokens, None, None, True

    alias = None
    expr_tokens = tokens
    if len(tokens) >= 3 and tokens[-2][2] == 0 and tokens[-2][3] == "WORD" and tokens[-2][4].upper() == "AS":
        if tokens[-1][2] == 0 and tokens[-1][3] in ("WORD", "QIDENT"):
            alias = _unquote_ident(tokens[-1])
            expr_tokens = tokens[:-2]
    elif len(tokens) >= 2 and tokens[-1][2] == 0 and tokens[-1][3] in ("WORD", "QIDENT"):
        last = tokens[-1]
        prev = tokens[-2]
        last_is_keyword = last[3] == "WORD" and last[4].upper() in _NON_ALIAS_KEYWORDS
        prev_is_op = prev[3] == "SYM" or (prev[3] == "WORD" and prev[4].upper() in (
            "AND", "OR", "NOT", "IS", "IN", "BETWEEN", "LIKE", "CASE", "WHEN",
            "THEN", "ELSE", "DISTINCT", "ALL", "ASC", "DESC", "AS", "FROM",
        ))
        if not last_is_keyword and not prev_is_op and prev[3] in (")", "WORD", "QIDENT", "STR", "NUM"):
            alias = _unquote_ident(last)
            expr_tokens = tokens[:-1]

    stripped = _strip_outer_parens(_redepth(expr_tokens))
    unqualified = None
    if len(stripped) == 1 and stripped[0][3] in ("WORD", "QIDENT"):
        unqualified = _unquote_ident(stripped[0])
        if alias is None:
            alias = unqualified
    elif (len(stripped) == 3
          and stripped[0][3] in ("WORD", "QIDENT")
          and stripped[1][4] == "."
          and stripped[2][3] in ("WORD", "QIDENT")):
        unqualified = _unquote_ident(stripped[2])
        if alias is None:
            alias = unqualified
    return stripped, alias, unqualified, False


def _extract_ctes(tokens):
    """Extract top-level WITH CTE definitions: {cte_name_lower: inner_tokens}."""
    ctes = {}
    if not tokens or tokens[0][3] != "WORD" or tokens[0][4].upper() != "WITH":
        return ctes, 0
    idx = 1
    n = len(tokens)
    if idx < n and tokens[idx][3] == "WORD" and tokens[idx][4].upper() == "RECURSIVE":
        idx += 1
    while idx < n:
        if tokens[idx][2] != 0 or tokens[idx][3] not in ("WORD", "QIDENT"):
            break
        cte_name = _unquote_ident(tokens[idx])
        idx += 1
        col_list = None
        if idx < n and tokens[idx][3] == "(":
            close = _matching_paren_index(tokens, idx)
            if close is None:
                break
            col_list = [_unquote_ident(p[0]) for p in _split_top_commas(tokens[idx + 1:close]) if p]
            idx = close + 1
        if idx >= n or tokens[idx][3] != "WORD" or tokens[idx][4].upper() != "AS":
            break
        idx += 1
        # Optional MATERIALIZED / NOT MATERIALIZED
        if idx < n and tokens[idx][3] == "WORD" and tokens[idx][4].upper() == "NOT":
            idx += 1
        if idx < n and tokens[idx][3] == "WORD" and tokens[idx][4].upper() == "MATERIALIZED":
            idx += 1
        if idx >= n or tokens[idx][3] != "(":
            break
        close = _matching_paren_index(tokens, idx)
        if close is None:
            break
        ctes[cte_name] = (_redepth(tokens[idx + 1:close]), col_list)
        idx = close + 1
        if idx < n and tokens[idx][2] == 0 and tokens[idx][4] == ",":
            idx += 1
            continue
        break
    return ctes, idx


_SELECT_TERMINATORS = frozenset((
    "FROM", "WHERE", "GROUP", "HAVING", "WINDOW", "UNION", "INTERSECT",
    "EXCEPT", "ORDER", "LIMIT", "OFFSET", "FETCH", "FOR",
))


def _extract_select_items(tokens, ctes, start_idx=0, _depth_guard=0):
    """Extract top-level SELECT items as [(expr_tokens, alias, unqualified, is_star), ...]."""
    if _depth_guard > 8:
        return []
    n = len(tokens)
    sel_idx = None
    for idx in range(start_idx, n):
        if tokens[idx][2] == 0 and tokens[idx][3] == "WORD" and tokens[idx][4].upper() == "SELECT":
            sel_idx = idx
            break
    if sel_idx is None:
        return []
    cur = sel_idx + 1
    # Handle SELECT DISTINCT [ON (...)] / SELECT ALL
    if cur < n and tokens[cur][2] == 0 and tokens[cur][3] == "WORD":
        upper = tokens[cur][4].upper()
        if upper == "ALL":
            cur += 1
        elif upper == "DISTINCT":
            cur += 1
            if cur + 1 < n and tokens[cur][3] == "WORD" and tokens[cur][4].upper() == "ON" and tokens[cur + 1][3] == "(":
                close = _matching_paren_index(tokens, cur + 1)
                if close is not None:
                    cur = close + 1
    end_idx = n
    from_idx = None
    for idx in range(cur, n):
        if tokens[idx][2] == 0 and tokens[idx][3] == "WORD" and tokens[idx][4].upper() in _SELECT_TERMINATORS:
            end_idx = idx
            if tokens[idx][4].upper() == "FROM":
                from_idx = idx
            break
    raw_items = _split_top_commas(tokens[cur:end_idx])
    parsed = [_parse_select_item(item) for item in raw_items]

    # If the top-level query is SELECT * FROM (<subquery>) or SELECT * FROM <cte>,
    # expand the column list from that single FROM source when runtime columns are absent.
    if len(parsed) == 1 and parsed[0][3] and from_idx is not None:
        expanded = _expand_star_from_source(tokens, from_idx, ctes, _depth_guard + 1)
        if expanded:
            return expanded
    return parsed


_FROM_TERMINATORS = frozenset((
    "WHERE", "GROUP", "HAVING", "WINDOW", "UNION", "INTERSECT", "EXCEPT",
    "ORDER", "LIMIT", "OFFSET", "FETCH", "FOR", "JOIN", "INNER", "LEFT",
    "RIGHT", "FULL", "CROSS", "NATURAL",
))


def _expand_star_from_source(tokens, from_idx, ctes, depth_guard):
    """Expand SELECT * when FROM has a single subquery or CTE."""
    n = len(tokens)
    idx = from_idx + 1
    if idx >= n:
        return None
    # Collect depth-0 FROM clause tokens to ensure there is only a single source (no join/comma).
    end_idx = n
    for j in range(idx, n):
        if tokens[j][2] == 0 and tokens[j][3] == "WORD" and tokens[j][4].upper() in _FROM_TERMINATORS:
            end_idx = j
            break
    from_slice = tokens[idx:end_idx]
    if any(t[2] == 0 and t[4] == "," for t in from_slice):
        return None
    if not from_slice:
        return None
    if from_slice[0][3] == "(":
        close = _matching_paren_index(from_slice, 0)
        if close is None:
            return None
        inner = _redepth(from_slice[1:close])
        inner_ctes, body_start = _extract_ctes(inner)
        merged_ctes = {**ctes, **inner_ctes}
        return _extract_select_items(inner, merged_ctes, start_idx=body_start, _depth_guard=depth_guard)
    if from_slice[0][3] in ("WORD", "QIDENT"):
        name = _unquote_ident(from_slice[0])
        if name in ctes:
            cte_tokens, col_list = ctes[name]
            inner_ctes, body_start = _extract_ctes(cte_tokens)
            items = _extract_select_items(cte_tokens, {**ctes, **inner_ctes}, start_idx=body_start,
                                          _depth_guard=depth_guard)
            if col_list and len(col_list) == len(items):
                items = [(expr, col, col, star) for (expr, _, _, star), col in zip(items, col_list)]
            return items
    return None


def _extract_top_order_limit(tokens, start_idx=0):
    """Find top-level ORDER BY token slice, LIMIT int, and OFFSET int."""
    n = len(tokens)
    order_start = None
    limit_idx = None
    offset_idx = None
    fetch_idx = None
    for_idx = None

    for idx in range(start_idx, n):
        tok = tokens[idx]
        if tok[2] != 0 or tok[3] != "WORD":
            continue
        upper = tok[4].upper()
        if upper == "ORDER" and idx + 1 < n and tokens[idx + 1][2] == 0 and tokens[idx + 1][3] == "WORD" and tokens[idx + 1][4].upper() == "BY":
            order_start = idx + 2
        elif upper == "LIMIT":
            limit_idx = idx
        elif upper == "OFFSET":
            offset_idx = idx
        elif upper == "FETCH":
            fetch_idx = idx
        elif upper == "FOR" and idx + 1 < n and tokens[idx + 1][3] == "WORD" and tokens[idx + 1][4].upper() in ("UPDATE", "SHARE", "NO", "KEY"):
            for_idx = idx

    order_tokens = None
    if order_start is not None:
        candidates = [i for i in (limit_idx, offset_idx, fetch_idx, for_idx) if i is not None and i >= order_start]
        order_end = min(candidates) if candidates else n
        order_tokens = tokens[order_start:order_end]

    limit = None
    if limit_idx is not None and limit_idx + 1 < n:
        nxt = tokens[limit_idx + 1]
        if nxt[3] == "NUM" and nxt[4].isdigit():
            limit = int(nxt[4])
    elif fetch_idx is not None:
        # FETCH {FIRST|NEXT} <N> {ROW|ROWS} ONLY
        cur = fetch_idx + 1
        if cur < n and tokens[cur][3] == "WORD" and tokens[cur][4].upper() in ("FIRST", "NEXT"):
            cur += 1
        if cur < n and tokens[cur][3] == "NUM" and tokens[cur][4].isdigit():
            limit = int(tokens[cur][4])

    offset = None
    if offset_idx is not None and offset_idx + 1 < n:
        nxt = tokens[offset_idx + 1]
        if nxt[3] == "NUM" and nxt[4].isdigit():
            offset = int(nxt[4])

    return order_tokens, limit, offset


def _parse_order_item_modifiers(item_tokens):
    """Strip trailing ASC/DESC and NULLS FIRST/LAST; return (expr_tokens, desc, nulls_first)."""
    toks = _redepth(item_tokens)
    end = len(toks)
    nulls_first = None
    desc = False

    if (end >= 2
            and toks[end - 2][2] == 0 and toks[end - 2][3] == "WORD" and toks[end - 2][4].upper() == "NULLS"
            and toks[end - 1][2] == 0 and toks[end - 1][3] == "WORD"
            and toks[end - 1][4].upper() in ("FIRST", "LAST")):
        nulls_first = toks[end - 1][4].upper() == "FIRST"
        end -= 2

    if end >= 1 and toks[end - 1][2] == 0 and toks[end - 1][3] == "WORD" and toks[end - 1][4].upper() in ("ASC", "DESC"):
        desc = toks[end - 1][4].upper() == "DESC"
        end -= 1

    return toks[:end], desc, nulls_first


# ---------------------------------------------------------------------------
# Safe pure-Python SQL expression evaluator over projected output columns
# ---------------------------------------------------------------------------

class _UnresolvableExpression(Exception):
    pass


def _sql_num(value):
    if value is None:
        return None
    if isinstance(value, Decimal):
        return value
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return Decimal(str(value))
    raise _UnresolvableExpression("non-numeric operand")


def _sql_cmp(left, right, op):
    if left is None or right is None:
        return None
    lc, rc = cell(left), cell(right)
    if lc[0] != rc[0]:
        if op in ("<>", "!="):
            return True
        if op == "=":
            return False
        raise _UnresolvableExpression("incompatible comparison types")
    a, b = lc[1], rc[1]
    if op == "=":
        return a == b
    if op in ("<>", "!="):
        return a != b
    if op == "<":
        return a < b
    if op == "<=":
        return a <= b
    if op == ">":
        return a > b
    if op == ">=":
        return a >= b
    raise _UnresolvableExpression(f"unsupported operator {op}")


def _sql_and(a, b):
    if a is False or b is False:
        return False
    if a is None or b is None:
        return None
    return bool(a) and bool(b)


def _sql_or(a, b):
    if a is True or b is True:
        return True
    if a is None or b is None:
        return None
    return bool(a) or bool(b)


def _sql_not(a):
    if a is None:
        return None
    return not bool(a)


def _substitute_projected_subexpressions(tokens, expr_to_col):
    """Replace token sequences matching non-trivial SELECT expressions with COLREF tokens."""
    if not expr_to_col:
        return tokens
    # Sort longest canonical patterns first so e.g. `grouping(a)+grouping(b)` matches whole.
    patterns = sorted(expr_to_col.items(), key=lambda pair: len(pair[0]), reverse=True)
    # Build canonical token stream for matching (preserving original tokens).
    out = list(tokens)
    changed = True
    while changed:
        changed = False
        canon = []
        for tok in out:
            if tok[3] == "STR":
                canon.append(tok[4])
            elif tok[3] == "QIDENT":
                canon.append(_unquote_ident(tok))
            elif tok[3] == "COLREF":
                canon.append(tok[4])
            else:
                canon.append(tok[4].lower())
        for pattern, col_idx in patterns:
            plen = len(pattern)
            if plen < 2 or plen > len(canon):
                continue
            for pos in range(len(canon) - plen + 1):
                if tuple(canon[pos:pos + plen]) == pattern:
                    start = out[pos][0]
                    end = out[pos + plen - 1][1]
                    depth = out[pos][2]
                    out[pos:pos + plen] = [(start, end, depth, "COLREF", f"@{col_idx}")]
                    changed = True
                    break
            if changed:
                break
    return _redepth(out)


class _ExprParser:
    """Recursive-descent compiler from a token slice to fn(row) -> value."""

    def __init__(self, tokens, resolve_ident):
        self.tokens = tokens
        self.pos = 0
        self.resolve_ident = resolve_ident

    def peek(self):
        return self.tokens[self.pos] if self.pos < len(self.tokens) else None

    def advance(self):
        tok = self.tokens[self.pos]
        self.pos += 1
        return tok

    def match_word(self, *words):
        tok = self.peek()
        if tok is not None and tok[3] == "WORD" and tok[4].upper() in words:
            self.pos += 1
            return tok[4].upper()
        return None

    def match_sym(self, *syms):
        tok = self.peek()
        if tok is not None and tok[3] == "SYM" and tok[4] in syms:
            self.pos += 1
            return tok[4]
        return None

    def parse(self):
        fn = self.parse_or()
        if self.pos != len(self.tokens):
            raise _UnresolvableExpression("unexpected trailing tokens")
        return fn

    def parse_or(self):
        left = self.parse_and()
        while self.match_word("OR"):
            right = self.parse_and()
            prev, nxt = left, right
            left = lambda row, a=prev, b=nxt: _sql_or(a(row), b(row))
        return left

    def parse_and(self):
        left = self.parse_not()
        while self.match_word("AND"):
            right = self.parse_not()
            prev, nxt = left, right
            left = lambda row, a=prev, b=nxt: _sql_and(a(row), b(row))
        return left

    def parse_not(self):
        if self.match_word("NOT"):
            inner = self.parse_not()
            return lambda row, f=inner: _sql_not(f(row))
        return self.parse_comparison()

    def parse_comparison(self):
        left = self.parse_additive()
        if self.match_word("IS"):
            neg = bool(self.match_word("NOT"))
            if not self.match_word("NULL"):
                raise _UnresolvableExpression("expected NULL after IS")
            return (lambda row, f=left: f(row) is not None) if neg else (lambda row, f=left: f(row) is None)
        op = self.match_sym("=", "<>", "!=", "<", "<=", ">", ">=")
        if op is not None:
            right = self.parse_additive()
            return lambda row, a=left, b=right, o=op: _sql_cmp(a(row), b(row), o)
        return left

    def parse_additive(self):
        left = self.parse_multiplicative()
        while True:
            op = self.match_sym("+", "-")
            if op is None:
                break
            right = self.parse_multiplicative()
            prev, nxt = left, right
            if op == "+":
                left = lambda row, a=prev, b=nxt: _bin_add(a(row), b(row))
            else:
                left = lambda row, a=prev, b=nxt: _bin_sub(a(row), b(row))
        return left

    def parse_multiplicative(self):
        left = self.parse_unary()
        while True:
            op = self.match_sym("*", "/")
            if op is None:
                break
            right = self.parse_unary()
            prev, nxt = left, right
            if op == "*":
                left = lambda row, a=prev, b=nxt: _bin_mul(a(row), b(row))
            else:
                left = lambda row, a=prev, b=nxt: _bin_div(a(row), b(row))
        return left

    def parse_unary(self):
        op = self.match_sym("+", "-")
        if op == "+":
            inner = self.parse_unary()
            return lambda row, f=inner: _sql_num(f(row))
        if op == "-":
            inner = self.parse_unary()
            return lambda row, f=inner: None if (v := _sql_num(f(row))) is None else -v
        return self.parse_primary()

    def parse_primary(self):
        tok = self.peek()
        if tok is None:
            raise _UnresolvableExpression("unexpected end of expression")
        if tok[3] == "(":
            self.advance()
            inner = self.parse_or()
            close = self.peek()
            if close is None or close[3] != ")":
                raise _UnresolvableExpression("unclosed parenthesis")
            self.advance()
            return inner
        if tok[3] == "COLREF":
            self.advance()
            idx = int(tok[4][1:])
            return lambda row, i=idx: row[i]
        if tok[3] == "NUM":
            self.advance()
            try:
                val = int(tok[4]) if tok[4].isdigit() else Decimal(tok[4])
            except InvalidOperation:
                raise _UnresolvableExpression("invalid number") from None
            return lambda row, v=val: v
        if tok[3] == "STR":
            self.advance()
            val = _unquote_str(tok[4])
            return lambda row, v=val: v
        if tok[3] == "WORD":
            upper = tok[4].upper()
            if upper == "NULL":
                self.advance()
                return lambda row: None
            if upper == "TRUE":
                self.advance()
                return lambda row: True
            if upper == "FALSE":
                self.advance()
                return lambda row: False
            if upper == "CASE":
                return self.parse_case()
            # Function call?
            if self.pos + 1 < len(self.tokens) and self.tokens[self.pos + 1][3] == "(":
                return self.parse_func()
        if tok[3] in ("WORD", "QIDENT"):
            parts = [_unquote_ident(self.advance())]
            while self.match_sym("."):
                nxt = self.peek()
                if nxt is None or nxt[3] not in ("WORD", "QIDENT"):
                    raise _UnresolvableExpression("expected identifier after '.'")
                parts.append(_unquote_ident(self.advance()))
            idx = self.resolve_ident(parts)
            if idx is None:
                raise _UnresolvableExpression("unprojected identifier")
            return lambda row, i=idx: row[i]
        raise _UnresolvableExpression(f"unsupported token {tok[4]!r}")

    def parse_case(self):
        self.advance()  # CASE
        base_fn = None
        if not (self.peek() and self.peek()[3] == "WORD" and self.peek()[4].upper() == "WHEN"):
            base_fn = self.parse_or()
        branches = []
        while self.match_word("WHEN"):
            cond = self.parse_or()
            if not self.match_word("THEN"):
                raise _UnresolvableExpression("expected THEN in CASE")
            result = self.parse_or()
            branches.append((cond, result))
        else_fn = lambda row: None
        if self.match_word("ELSE"):
            else_fn = self.parse_or()
        if not self.match_word("END"):
            raise _UnresolvableExpression("expected END in CASE")
        if not branches:
            raise _UnresolvableExpression("CASE without WHEN")

        if base_fn is None:
            def eval_searched(row, br=branches, el=else_fn):
                for cond_fn, res_fn in br:
                    if cond_fn(row) is True:
                        return res_fn(row)
                return el(row)
            return eval_searched

        def eval_simple(row, bf=base_fn, br=branches, el=else_fn):
            target = bf(row)
            for val_fn, res_fn in br:
                if _sql_cmp(target, val_fn(row), "=") is True:
                    return res_fn(row)
            return el(row)
        return eval_simple

    def parse_func(self):
        name = self.advance()[4].upper()
        self.advance()  # '('
        args = []
        if self.peek() and self.peek()[3] != ")":
            args.append(self.parse_or())
            while self.match_sym(","):
                args.append(self.parse_or())
        if not (self.peek() and self.peek()[3] == ")"):
            raise _UnresolvableExpression("unclosed function call")
        self.advance()
        if name == "COALESCE" and args:
            def eval_coalesce(row, fns=args):
                for fn in fns:
                    v = fn(row)
                    if v is not None:
                        return v
                return None
            return eval_coalesce
        if name == "NULLIF" and len(args) == 2:
            a_fn, b_fn = args
            return lambda row, a=a_fn, b=b_fn: None if _sql_cmp(a(row), b(row), "=") is True else a(row)
        if name == "ABS" and len(args) == 1:
            return lambda row, f=args[0]: None if (v := _sql_num(f(row))) is None else abs(v)
        if name == "LOWER" and len(args) == 1:
            return lambda row, f=args[0]: None if (v := f(row)) is None else str(v).lower()
        if name == "UPPER" and len(args) == 1:
            return lambda row, f=args[0]: None if (v := f(row)) is None else str(v).upper()
        if name in ("SUBSTRING", "SUBSTR") and len(args) in (2, 3):
            def eval_substr(row, fns=args):
                s = fns[0](row)
                start = fns[1](row)
                if s is None or start is None:
                    return None
                s = str(s)
                idx0 = max(0, int(start) - 1)
                if len(fns) == 2:
                    return s[idx0:]
                length = fns[2](row)
                if length is None:
                    return None
                return s[idx0:idx0 + max(0, int(length))]
            return eval_substr
        raise _UnresolvableExpression(f"unsupported function {name}")


def _bin_add(a, b):
    na, nb = _sql_num(a), _sql_num(b)
    return None if na is None or nb is None else na + nb


def _bin_sub(a, b):
    na, nb = _sql_num(a), _sql_num(b)
    return None if na is None or nb is None else na - nb


def _bin_mul(a, b):
    na, nb = _sql_num(a), _sql_num(b)
    return None if na is None or nb is None else na * nb


def _bin_div(a, b):
    na, nb = _sql_num(a), _sql_num(b)
    if na is None or nb is None or nb == 0:
        return None
    return na / nb


def _unique_lookup(mapping, key):
    indices = mapping.get(key)
    if indices and len(indices) == 1:
        return indices[0]
    return None


def parse_order_spec(sql, columns=None, null_order="postgres"):
    """Extract the top-level ORDER BY / LIMIT validation contract from SQL.

    columns: optional sequence of output column names from cursor.description
    (authoritative for SELECT * queries).
    """
    if not isinstance(sql, str) or not sql.strip():
        return OrderSpec(has_order_by=False, null_order=null_order)
    if null_order not in _VALID_NULL_ORDERS:
        raise ValueError(f"unknown null_order: {null_order!r}")

    cleaned = sql.strip().rstrip(";").strip()
    tokens = _strip_outer_parens(_tokenize(cleaned))
    tokens = _redepth(tokens)
    if not tokens:
        return OrderSpec(has_order_by=False, null_order=null_order)

    ctes, body_start = _extract_ctes(tokens)
    order_tokens, limit, offset = _extract_top_order_limit(tokens, start_idx=body_start)
    if order_tokens is None:
        return OrderSpec(has_order_by=False, limit=limit, offset=offset, null_order=null_order)

    select_items = _extract_select_items(tokens, ctes, start_idx=body_start)
    has_star = any(item[3] for item in select_items)

    # Build lookup maps from the SELECT list and/or runtime output column names.
    expr_map = {}       # canonical token tuple -> list[col_idx]
    alias_map = {}      # lower alias -> list[col_idx]
    unqual_map = {}     # lower unqualified source col -> list[col_idx]
    expr_to_col = {}    # unique non-trivial canonical expr -> col_idx (for sub-expr substitution)

    if columns is not None:
        num_columns = len(columns)
        for idx, col_name in enumerate(columns):
            if isinstance(col_name, str) and col_name:
                alias_map.setdefault(col_name.lower(), []).append(idx)
        # If the SELECT list has the exact same width and no '*', also attach
        # SELECT expressions (needed for ORDER BY sum(x) or ORDER BY cs1.s1).
        if not has_star and len(select_items) == num_columns:
            for idx, (expr_toks, alias, unqual, _) in enumerate(select_items):
                canon = _canonical_tokens(expr_toks)
                if canon:
                    expr_map.setdefault(canon, []).append(idx)
                if alias and idx not in alias_map.get(alias, ()):
                    alias_map.setdefault(alias, []).append(idx)
                if unqual:
                    unqual_map.setdefault(unqual, []).append(idx)
    elif not has_star and select_items:
        num_columns = len(select_items)
        for idx, (expr_toks, alias, unqual, _) in enumerate(select_items):
            canon = _canonical_tokens(expr_toks)
            if canon:
                expr_map.setdefault(canon, []).append(idx)
            if alias:
                alias_map.setdefault(alias, []).append(idx)
            if unqual:
                unqual_map.setdefault(unqual, []).append(idx)
    else:
        num_columns = None

    for canon, indices in expr_map.items():
        if len(indices) == 1 and len(canon) >= 2:
            expr_to_col[canon] = indices[0]

    def resolve_ident(parts):
        if len(parts) == 1:
            name = parts[0]
            idx = _unique_lookup(alias_map, name)
            if idx is not None:
                return idx
            idx = _unique_lookup(expr_map, (name,))
            if idx is not None:
                return idx
            return _unique_lookup(unqual_map, name)
        # Qualified tbl.col: check exact expr match first (e.g. cs1.s1 vs cs2.s1).
        canon = tuple(part for p in parts for part in (p, "."))[:-1]
        idx = _unique_lookup(expr_map, canon)
        if idx is not None:
            return idx
        # Fall back to unqualified column name only when unambiguous.
        tail = parts[-1]
        idx = _unique_lookup(alias_map, tail)
        if idx is not None:
            return idx
        return _unique_lookup(unqual_map, tail)

    raw_order_items = _split_top_commas(order_tokens)
    resolved = []
    unprojected = []
    stopped = False

    for item in raw_order_items:
        expr_toks, desc, nulls_first = _parse_order_item_modifiers(item)
        source = cleaned[expr_toks[0][0]:expr_toks[-1][1]].strip() if expr_toks else ""
        if stopped:
            unprojected.append(source)
            continue

        stripped = _strip_outer_parens(_redepth(expr_toks))
        key = None

        # 1. Positional ordinal (1-based column index).
        if len(stripped) == 1 and stripped[0][3] == "NUM" and stripped[0][4].isdigit():
            ordinal = int(stripped[0][4])
            if ordinal >= 1 and (num_columns is None or ordinal <= num_columns):
                key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                               index=ordinal - 1, kind="column")

        # 2. Bare output alias / runtime column name takes SQL precedence over input columns.
        if key is None and len(stripped) == 1 and stripped[0][3] in ("WORD", "QIDENT"):
            idx = _unique_lookup(alias_map, _unquote_ident(stripped[0]))
            if idx is not None:
                key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                               index=idx, kind="column")

        # 3. Exact SELECT expression match (handles aggregates & qualified refs like cs1.s1).
        if key is None:
            canon = _canonical_tokens(stripped)
            idx = _unique_lookup(expr_map, canon)
            if idx is not None:
                key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                               index=idx, kind="column")

        # 4. Direct identifier fallback (unqualified source column or unambiguous table.col).
        if key is None and stripped:
            if len(stripped) == 1 and stripped[0][3] in ("WORD", "QIDENT"):
                idx = resolve_ident([_unquote_ident(stripped[0])])
                if idx is not None:
                    key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                                   index=idx, kind="column")
            elif (len(stripped) == 3
                  and stripped[0][3] in ("WORD", "QIDENT")
                  and stripped[1][4] == "."
                  and stripped[2][3] in ("WORD", "QIDENT")):
                idx = resolve_ident([_unquote_ident(stripped[0]), _unquote_ident(stripped[2])])
                if idx is not None:
                    key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                                   index=idx, kind="column")

        # 4. Computable expression built from projected columns / SELECT sub-expressions.
        if key is None and stripped:
            subbed = _substitute_projected_subexpressions(stripped, expr_to_col)
            try:
                evaluator = _ExprParser(subbed, resolve_ident).parse()
                key = OrderKey(source=source, desc=desc, nulls_first=nulls_first,
                               evaluator=evaluator, kind="expression")
            except _UnresolvableExpression:
                key = None

        if key is None:
            stopped = True
            unprojected.append(source)
        else:
            resolved.append(key)

    return OrderSpec(
        has_order_by=True,
        keys=tuple(resolved),
        total_order_keys=len(raw_order_items),
        unprojected_keys=tuple(unprojected),
        limit=limit,
        offset=offset,
        null_order=null_order,
    )


# ---------------------------------------------------------------------------
# In-memory validation (shared semantics with disk-backed isolation.py)
# ---------------------------------------------------------------------------

def coerce_order_spec(*, sql=None, columns=None, order=None, null_order="postgres"):
    """Build an OrderSpec from an OrderSpec, sequence of OrderKey, or SQL text."""
    if order is not None:
        if isinstance(order, OrderSpec):
            return order
        keys = tuple(order)
        return OrderSpec(
            has_order_by=bool(keys),
            keys=keys,
            total_order_keys=len(keys),
            null_order=null_order,
        )
    if sql is not None:
        return parse_order_spec(sql, columns=columns, null_order=null_order)
    return None


def _multiset_equal(left_rows, right_rows):
    if len(left_rows) != len(right_rows):
        return False
    left = sorted(tuple(cell(v) for v in row) for row in left_rows)
    right = sorted(tuple(cell(v) for v in row) for row in right_rows)
    return all(equal_cells(a, b) for a, b in zip(left, right))


def sub_multiset_match(actual_rows, pool_rows):
    """Return True iff actual_rows is a sub-multiset of pool_rows under equal_cells."""
    if len(actual_rows) > len(pool_rows):
        return False
    pool_norm = [tuple(cell(v) for v in row) for row in pool_rows]
    exact_counts = Counter(pool_norm)
    remaining_actual = []
    for row in actual_rows:
        norm = tuple(cell(v) for v in row)
        if exact_counts[norm] > 0:
            exact_counts[norm] -= 1
        else:
            remaining_actual.append(norm)
    if not remaining_actual:
        return True
    # Only rows differing within numeric tolerance remain; match greedily against unused pool rows.
    unused_pool = []
    for norm, count in exact_counts.items():
        unused_pool.extend([norm] * count)
    used = [False] * len(unused_pool)
    for act in remaining_actual:
        matched = False
        for idx, cand in enumerate(unused_pool):
            if not used[idx] and equal_cells(act, cand):
                used[idx] = True
                matched = True
                break
        if not matched:
            return False
    return True


def _validate_limit_boundary_rows(actual, expected, spec, actual_cutoff, boundary_peers):
    """Validate LIMIT-reached rows when boundary ties may differ from reference."""
    tracker = OrderTracker(spec)
    ref_keys = [tracker.extract_key(row) for row in expected]
    ref_cutoff = ref_keys[0]
    for key in ref_keys[1:]:
        if compare_key_tuples(ref_cutoff, key, spec, allow_tolerance=True) < 0:
            ref_cutoff = key
    if compare_key_tuples(actual_cutoff, ref_cutoff, spec, allow_tolerance=True) != 0:
        raise ValueError("result mismatch against DuckDB warm-up")

    ref_strict = [row for row, key in zip(expected, ref_keys)
                  if compare_key_tuples(key, ref_cutoff, spec, allow_tolerance=True) < 0]
    ref_boundary = [row for row, key in zip(expected, ref_keys)
                    if compare_key_tuples(key, ref_cutoff, spec, allow_tolerance=True) == 0]

    act_keys = [tracker.extract_key(row) for row in actual]
    act_strict = [row for row, key in zip(actual, act_keys)
                  if compare_key_tuples(key, actual_cutoff, spec, allow_tolerance=True) < 0]
    act_boundary = [row for row, key in zip(actual, act_keys)
                    if compare_key_tuples(key, actual_cutoff, spec, allow_tolerance=True) == 0]

    if not _multiset_equal(act_strict, ref_strict) or len(act_boundary) != len(ref_boundary):
        raise ValueError("result mismatch against DuckDB warm-up")

    if boundary_peers is None:
        raise LimitBoundaryMismatchError(
            "result mismatch against DuckDB warm-up at LIMIT boundary peer group"
        )

    valid_pool = [row for row in boundary_peers
                  if compare_key_tuples(tracker.extract_key(row), actual_cutoff, spec, allow_tolerance=True) == 0]
    if not sub_multiset_match(act_boundary, valid_pool):
        raise ValueError("result mismatch against DuckDB warm-up: invalid LIMIT boundary peer row")


def validate_rows(actual, expected, *, sql=None, columns=None, order=None,
                  null_order="postgres", boundary_peers=None):
    """Validate actual rows against expected rows; return the validation scope receipt.

    Raises ValueError / OrderMismatchError / LimitBoundaryMismatchError on mismatch.
    """
    actual_list = list(actual)
    expected_list = list(expected)
    spec = coerce_order_spec(sql=sql, columns=columns, order=order, null_order=null_order)

    if len(actual_list) != len(expected_list):
        raise ValueError("result shape mismatch against DuckDB warm-up")
    if actual_list and expected_list:
        width = len(expected_list[0])
        if any(len(row) != width for row in expected_list) or any(len(row) != width for row in actual_list):
            raise ValueError("result shape mismatch against DuckDB warm-up")

    if spec is not None and spec.limit is not None and len(actual_list) > spec.limit:
        raise ValueError("result mismatch against DuckDB warm-up: row count exceeds LIMIT")

    actual_cutoff = None
    if spec is not None and spec.validates_order:
        tracker = OrderTracker(spec)
        for row in actual_list:
            actual_cutoff = tracker.advance(row)

    limit_reached = bool(spec is not None and spec.limit is not None and len(actual_list) == spec.limit)

    if not _multiset_equal(actual_list, expected_list):
        if spec is not None and spec.validates_order and limit_reached and actual_list:
            _validate_limit_boundary_rows(actual_list, expected_list, spec, actual_cutoff, boundary_peers)
            return validation_scope(spec, row_count=len(actual_list), boundary_tie_pool=True)
        raise ValueError("result mismatch against DuckDB warm-up")

    return validation_scope(
        spec,
        row_count=len(actual_list),
        boundary_tie_pool=bool(boundary_peers is not None and limit_reached and spec is not None and spec.validates_order),
    )


def equal_rows(actual, expected, *, sql=None, columns=None, order=None,
               null_order="postgres", boundary_peers=None):
    """Boolean wrapper around validate_rows for in-memory result validation."""
    try:
        validate_rows(
            actual,
            expected,
            sql=sql,
            columns=columns,
            order=order,
            null_order=null_order,
            boundary_peers=boundary_peers,
        )
    except ValueError:
        return False
    return True
