#!/usr/bin/env python3
"""
LionSQL -> DuckDB Real-Time Apache Arrow IPC CDC Worker
- Subscribes to GET /api/cdc/stream?table=<name>&format=arrow
- Dynamically creates DuckDB target table from incoming Arrow Schema
- Applies SNAPSHOT/INSERT/UPDATE/DELETE batches transactionally via PyArrow zero-copy scan
- Persists last_lsn checkpoint in DuckDB and auto-reconnects with exponential backoff
"""

import argparse
import json
import os
import signal
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import duckdb
import pyarrow as pa
import pyarrow.ipc as ipc

META_COLS = {"_lsn", "_ts", "_op", "_key"}


def arrow_type_to_duckdb(dt: pa.DataType) -> str:
    if pa.types.is_int64(dt) or pa.types.is_int32(dt):
        return "BIGINT"
    if pa.types.is_float64(dt):
        return "DOUBLE"
    if pa.types.is_float32(dt):
        return "FLOAT"
    if pa.types.is_boolean(dt):
        return "BOOLEAN"
    if pa.types.is_timestamp(dt):
        return "TIMESTAMP"
    if pa.types.is_date(dt):
        return "DATE"
    if pa.types.is_time(dt):
        return "TIME"
    if pa.types.is_binary(dt) or pa.types.is_large_binary(dt):
        return "BLOB"
    return "VARCHAR"


def quote_ident(name: str) -> str:
    return '"' + name.replace('"', '""') + '"'


def init_checkpoint_store(con: duckdb.DuckDBPyConnection) -> None:
    con.execute("""
        CREATE TABLE IF NOT EXISTS _lionsql_cdc_checkpoint (
            table_name VARCHAR PRIMARY KEY,
            last_lsn BIGINT NOT NULL
        );
    """)


def get_last_checkpoint_lsn(con: duckdb.DuckDBPyConnection, table_name: str) -> int:
    row = con.execute(
        "SELECT last_lsn FROM _lionsql_cdc_checkpoint WHERE table_name = ?",
        [table_name],
    ).fetchone()
    return int(row[0]) if row else 0


def ensure_table_from_arrow_schema(
    con: duckdb.DuckDBPyConnection,
    con_lock: threading.Lock,
    table_name: str,
    schema: pa.Schema,
    pk_col: str,
) -> list[str]:
    data_cols: list[tuple[str, str]] = []
    for field in schema:
        if field.name in META_COLS:
            continue
        data_cols.append((field.name, arrow_type_to_duckdb(field.type)))

    if not data_cols:
        raise ValueError(f"Arrow schema for table '{table_name}' has no data columns")

    col_names = [c[0] for c in data_cols]
    effective_pk = pk_col if pk_col in col_names else col_names[0]

    col_defs = []
    for name, sql_type in data_cols:
        pk_suffix = " PRIMARY KEY" if name == effective_pk else ""
        col_defs.append(f"{quote_ident(name)} {sql_type}{pk_suffix}")

    ddl = f"CREATE TABLE IF NOT EXISTS {quote_ident(table_name)} ({', '.join(col_defs)});"
    with con_lock:
        con.execute(ddl)
    return col_names


def apply_arrow_batch(
    con: duckdb.DuckDBPyConnection,
    con_lock: threading.Lock,
    table_name: str,
    data_cols: list[str],
    pk_col: str,
    batch: pa.RecordBatch,
) -> int:
    if batch.num_rows == 0:
        return 0

    effective_pk = pk_col if pk_col in data_cols else data_cols[0]
    quoted_table = quote_ident(table_name)
    quoted_cols = ", ".join(quote_ident(c) for c in data_cols)
    quoted_pk = quote_ident(effective_pk)

    with con_lock:
        con.register("_cdc_batch", batch)
        try:
            con.begin()
            # Apply latest state per primary key for SNAPSHOT (4), INSERT (1), UPDATE (2)
            con.execute(f"""
                INSERT OR REPLACE INTO {quoted_table} ({quoted_cols})
                SELECT {quoted_cols}
                FROM (
                    SELECT {quoted_cols},
                           ROW_NUMBER() OVER (PARTITION BY {quoted_pk} ORDER BY _lsn DESC) AS rn
                    FROM _cdc_batch
                    WHERE _op IN (1, 2, 4)
                )
                WHERE rn = 1;
            """)
            # Apply DELETE (3) using _key (DELETE events may have NULL data columns)
            con.execute(f"""
                DELETE FROM {quoted_table}
                WHERE CAST({quoted_pk} AS VARCHAR) IN (
                    SELECT _key FROM _cdc_batch WHERE _op = 3 AND _key IS NOT NULL
                );
            """)
            max_lsn_row = con.execute("SELECT MAX(_lsn) FROM _cdc_batch").fetchone()
            if max_lsn_row and max_lsn_row[0] is not None:
                con.execute(
                    "INSERT OR REPLACE INTO _lionsql_cdc_checkpoint (table_name, last_lsn) VALUES (?, ?)",
                    [table_name, int(max_lsn_row[0])],
                )
            con.commit()
        except Exception:
            con.rollback()
            raise
        finally:
            con.unregister("_cdc_batch")
    return batch.num_rows


def start_query_http_server(
    con: duckdb.DuckDBPyConnection,
    con_lock: threading.Lock,
    default_table: str,
    port: int,
) -> None:
    default_sql = f"SELECT * FROM {quote_ident(default_table)} ORDER BY 1"

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            parsed = urllib.parse.urlparse(self.path)
            qs = urllib.parse.parse_qs(parsed.query)
            sql = qs.get("sql", [default_sql])[0]
            try:
                with con_lock:
                    cur = con.execute(sql)
                    cols = [d[0] for d in cur.description] if cur.description else []
                    rows = cur.fetchall()
                payload = json.dumps({"columns": cols, "rows": rows}, default=str).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(payload)
            except Exception as exc:
                err_payload = json.dumps({"error": str(exc)}).encode("utf-8")
                self.send_response(400)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(err_payload)

        def log_message(self, format, *args):
            pass

    srv = ThreadingHTTPServer(("127.0.0.1", port), Handler)
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()


def main() -> int:
    parser = argparse.ArgumentParser(description="LionSQL Arrow CDC -> DuckDB worker")
    parser.add_argument("--base-url", default="http://127.0.0.1:8090")
    parser.add_argument("--table", default="orders")
    parser.add_argument("--pk", default="id", help="Primary key column name (defaults to 'id' or first column)")
    parser.add_argument("--db", default="analytics.duckdb")
    parser.add_argument("--consumer-id", default="duckdb_arrow_worker_1")
    parser.add_argument("--from-lsn", type=int, default=0)
    parser.add_argument("--api-key", default=os.environ.get("LIONSQL_API_KEY", ""), help="API key for LionSQL /api/cdc/stream")
    parser.add_argument("--token", default=os.environ.get("LIONSQL_TOKEN", ""), help="Bearer JWT token for LionSQL /api/cdc/stream")
    parser.add_argument("--http-port", type=int, default=0, help="Optional HTTP port to query DuckDB via GET /?sql=...")
    parser.add_argument("--pg-host", default="127.0.0.1", help="Host for optional PGWire server")
    parser.add_argument("--pg-port", type=int, default=0, help="Optional PostgreSQL Wire Protocol port (e.g. 5435) for DBeaver/psql")
    parser.add_argument("--expect-rows", type=int, default=0, help="Exit after ingesting at least N rows (for testing)")
    args = parser.parse_args()

    stop_event = threading.Event()

    def _handle_sig(_signum, _frame):
        stop_event.set()

    signal.signal(signal.SIGINT, _handle_sig)
    signal.signal(signal.SIGTERM, _handle_sig)

    con = duckdb.connect(args.db)
    con_lock = threading.Lock()
    init_checkpoint_store(con)
    if args.http_port > 0:
        start_query_http_server(con, con_lock, args.table, args.http_port)
    if args.pg_port > 0:
        from duckdb_pg_server import start_pgwire_server
        start_pgwire_server(con, con_lock, args.pg_host, args.pg_port)
        print(f"[DuckDB PGWire] Listening on {args.pg_host}:{args.pg_port}", file=sys.stderr, flush=True)

    total_ingested = 0
    retry_delay = 1.0
    data_cols: list[str] = []

    while not stop_event.is_set():
        with con_lock:
            saved_lsn = get_last_checkpoint_lsn(con, args.table)
        resume_lsn = max(saved_lsn, args.from_lsn)

        url = (
            f"{args.base_url}/api/cdc/stream"
            f"?table={urllib.parse.quote(args.table)}&format=arrow"
            f"&consumer_id={urllib.parse.quote(args.consumer_id)}&from_lsn={resume_lsn}"
        )
        headers = {"Accept": "application/vnd.apache.arrow.stream"}
        if args.api_key:
            headers["X-API-Key"] = args.api_key
        if args.token:
            headers["Authorization"] = f"Bearer {args.token}"
        req = urllib.request.Request(url, headers=headers)

        try:
            with urllib.request.urlopen(req, timeout=None) as resp:
                retry_delay = 1.0
                reader = ipc.open_stream(resp)
                data_cols = ensure_table_from_arrow_schema(
                    con, con_lock, args.table, reader.schema, args.pk
                )
                for batch in reader:
                    if stop_event.is_set():
                        break
                    rows = apply_arrow_batch(con, con_lock, args.table, data_cols, args.pk, batch)
                    total_ingested += rows
                    if args.expect_rows > 0 and total_ingested >= args.expect_rows:
                        stop_event.set()
                        break
        except (urllib.error.URLError, ConnectionError, OSError) as exc:
            if stop_event.is_set() or args.expect_rows > 0:
                if args.expect_rows > 0:
                    raise
                break
            print(
                f"[Arrow-DuckDB] stream disconnected ({exc}); reconnecting in {retry_delay:.1f}s...",
                file=sys.stderr,
                flush=True,
            )
            stop_event.wait(retry_delay)
            retry_delay = min(retry_delay * 2.0, 16.0)

    if data_cols:
        with con_lock:
            summary = con.execute(
                f"SELECT COUNT(*), COALESCE(SUM(amount), 0) FROM {quote_ident(args.table)}"
            ).fetchone() if "amount" in data_cols else con.execute(
                f"SELECT COUNT(*), 0 FROM {quote_ident(args.table)}"
            ).fetchone()
        print(f"INGESTED={total_ingested} DUCKDB_COUNT={summary[0]} DUCKDB_SUM={summary[1]:.2f}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
