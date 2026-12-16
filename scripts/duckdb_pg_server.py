#!/usr/bin/env python3
"""
Lightweight PostgreSQL Wire Protocol v3 (PGWire) Server for DuckDB.
Allows DBeaver, psql, Superset, and PostgreSQL drivers to connect to DuckDB
over a TCP port (default 127.0.0.1:5435) with zero extra dependencies.

Usage (standalone):
  uv run --with duckdb python scripts/duckdb_pg_server.py --db analytics.duckdb --port 5435
"""

import argparse
import signal
import socketserver
import struct
import sys
import threading

import duckdb

# PostgreSQL OIDs for common DuckDB column types
OID_BOOL = 16
OID_INT8 = 20
OID_INT4 = 23
OID_TEXT = 25
OID_FLOAT4 = 700
OID_FLOAT8 = 701
OID_DATE = 1082
OID_TIME = 1083
OID_TIMESTAMP = 1114


def _type_to_oid(type_obj) -> int:
    s = str(type_obj).upper()
    if "BOOL" in s:
        return OID_BOOL
    if "BIGINT" in s or "INT64" in s or "HUGEINT" in s:
        return OID_INT8
    if "INT" in s:
        return OID_INT4
    if "FLOAT" in s or "REAL" in s:
        return OID_FLOAT4
    if "DOUBLE" in s or "DECIMAL" in s or "NUMERIC" in s:
        return OID_FLOAT8
    if s == "DATE":
        return OID_DATE
    if s == "TIME":
        return OID_TIME
    if "TIMESTAMP" in s:
        return OID_TIMESTAMP
    return OID_TEXT


def _msg(tag: bytes, payload: bytes) -> bytes:
    return tag + struct.pack("!I", 4 + len(payload)) + payload


def _param_status(key: str, val: str) -> bytes:
    return _msg(b"S", key.encode("utf-8") + b"\x00" + val.encode("utf-8") + b"\x00")


def _ready_for_query(status: bytes = b"I") -> bytes:
    return _msg(b"Z", status)


def _error_response(message: str, code: str = "42000") -> bytes:
    payload = b"SERROR\x00C" + code.encode("ascii") + b"\x00M" + message.encode("utf-8") + b"\x00\x00"
    return _msg(b"E", payload)


def _row_description(cols: list[tuple[str, int]]) -> bytes:
    buf = bytearray(struct.pack("!H", len(cols)))
    for name, oid in cols:
        buf.extend(name.encode("utf-8") + b"\x00")
        # table_oid(4), col_attr(2), type_oid(4), type_len(2), type_mod(4), format(2=text 0)
        buf.extend(struct.pack("!IhIhih", 0, 0, oid, -1, -1, 0))
    return _msg(b"T", bytes(buf))


def _data_row(row: tuple) -> bytes:
    buf = bytearray(struct.pack("!H", len(row)))
    for val in row:
        if val is None:
            buf.extend(struct.pack("!i", -1))
        else:
            if isinstance(val, bool):
                raw = b"t" if val else b"f"
            else:
                raw = str(val).encode("utf-8")
            buf.extend(struct.pack("!i", len(raw)))
            buf.extend(raw)
    return _msg(b"D", bytes(buf))


def _command_complete(tag: str) -> bytes:
    return _msg(b"C", tag.encode("utf-8") + b"\x00")


def _recv_exact(sock, n: int) -> bytes:
    chunks = []
    rem = n
    while rem > 0:
        chunk = sock.recv(rem)
        if not chunk:
            raise EOFError("connection closed")
        chunks.append(chunk)
        rem -= len(chunk)
    return b"".join(chunks)


def _exec_sql(con: duckdb.DuckDBPyConnection, con_lock: threading.Lock, sql: str) -> bytes:
    q = sql.strip()
    if not q:
        return _msg(b"I", b"")

    # Handle minimal PostgreSQL JDBC / psql session probes gracefully
    upper = q.upper()
    if upper in ("BEGIN", "BEGIN TRANSACTION", "START TRANSACTION"):
        with con_lock:
            con.execute("BEGIN")
        return _command_complete("BEGIN")
    if upper in ("COMMIT", "END", "COMMIT TRANSACTION"):
        with con_lock:
            con.execute("COMMIT")
        return _command_complete("COMMIT")
    if upper in ("ROLLBACK", "ABORT", "ROLLBACK TRANSACTION"):
        with con_lock:
            con.execute("ROLLBACK")
        return _command_complete("ROLLBACK")
    if upper.startswith("SET ") or upper.startswith("DISCARD "):
        return _command_complete("SET")
    if upper == "SELECT VERSION()":
        out = bytearray()
        out.extend(_row_description([("version", OID_TEXT)]))
        out.extend(_data_row((f"PostgreSQL 15.0 (DuckDB {duckdb.__version__} PGWire)",)))
        out.extend(_command_complete("SELECT 1"))
        return bytes(out)

    with con_lock:
        cur = con.execute(q)
        if cur.description:
            cols = [(d[0], _type_to_oid(d[1])) for d in cur.description]
            rows = cur.fetchall()
            out = bytearray()
            out.extend(_row_description(cols))
            for r in rows:
                out.extend(_data_row(r))
            out.extend(_command_complete(f"SELECT {len(rows)}"))
            return bytes(out)
        return _command_complete("OK")


def _handle_pg_client(sock, con: duckdb.DuckDBPyConnection, con_lock: threading.Lock) -> None:
    try:
        # 1. Startup / optional SSLRequest
        while True:
            hdr = _recv_exact(sock, 4)
            length = struct.unpack("!I", hdr)[0]
            body = _recv_exact(sock, length - 4)
            code = struct.unpack("!I", body[:4])[0]
            if code == 80877103:  # SSLRequest
                sock.sendall(b"N")
                continue
            if code == 80877104:  # CancelRequest
                return
            break

        # 2. Auth OK + standard PostgreSQL parameters
        greeting = bytearray()
        greeting.extend(_msg(b"R", struct.pack("!I", 0)))  # AuthenticationOk
        greeting.extend(_param_status("server_version", "15.0"))
        greeting.extend(_param_status("client_encoding", "UTF8"))
        greeting.extend(_param_status("standard_conforming_strings", "on"))
        greeting.extend(_param_status("DateStyle", "ISO, MDY"))
        greeting.extend(_msg(b"K", struct.pack("!II", 1, 1)))
        greeting.extend(_ready_for_query())
        sock.sendall(bytes(greeting))

        statements: dict[str, str] = {}
        portals: dict[str, tuple[str, list[str]]] = {}

        # 3. Main message loop
        while True:
            tag = _recv_exact(sock, 1)
            (length,) = struct.unpack("!I", _recv_exact(sock, 4))
            payload = _recv_exact(sock, length - 4) if length > 4 else b""

            if tag == b"X":  # Terminate
                return
            elif tag == b"Q":  # Simple Query
                sql = payload.rstrip(b"\x00").decode("utf-8", errors="replace")
                try:
                    sock.sendall(_exec_sql(con, con_lock, sql) + _ready_for_query())
                except Exception as exc:
                    sock.sendall(_error_response(str(exc)) + _ready_for_query())
            elif tag == b"P":  # Parse
                parts = payload.split(b"\x00", 2)
                stmt_name = parts[0].decode("utf-8")
                sql = parts[1].decode("utf-8", errors="replace")
                statements[stmt_name] = sql
                sock.sendall(_msg(b"1", b""))  # ParseComplete
            elif tag == b"B":  # Bind
                idx0 = payload.find(b"\x00")
                portal_name = payload[:idx0].decode("utf-8")
                rest = payload[idx0 + 1 :]
                idx1 = rest.find(b"\x00")
                stmt_name = rest[:idx1].decode("utf-8")
                portals[portal_name] = (statements.get(stmt_name, ""), [])
                sock.sendall(_msg(b"2", b""))  # BindComplete
            elif tag == b"D":  # Describe
                kind = payload[:1]
                name = payload[1:].rstrip(b"\x00").decode("utf-8")
                sql = statements.get(name, "") if kind == b"S" else portals.get(name, ("", []))[0]
                if not sql.strip():
                    sock.sendall(_msg(b"n", b""))  # NoData
                else:
                    sock.sendall(_msg(b"t", struct.pack("!H", 0)) + _msg(b"n", b""))
            elif tag == b"E":  # Execute
                idx0 = payload.find(b"\x00")
                portal_name = payload[:idx0].decode("utf-8")
                sql, _ = portals.get(portal_name, ("", []))
                try:
                    sock.sendall(_exec_sql(con, con_lock, sql))
                except Exception as exc:
                    sock.sendall(_error_response(str(exc)))
            elif tag == b"C":  # Close
                sock.sendall(_msg(b"3", b""))  # CloseComplete
            elif tag == b"S":  # Sync
                sock.sendall(_ready_for_query())
    except (EOFError, ConnectionResetError, BrokenPipeError):
        return


class _PGWireTCPServer(socketserver.ThreadingMixIn, socketserver.TCPServer):
    allow_reuse_address = True
    daemon_threads = True


def start_pgwire_server(
    con: duckdb.DuckDBPyConnection,
    con_lock: threading.Lock,
    host: str = "127.0.0.1",
    port: int = 5435,
) -> _PGWireTCPServer:
    class Handler(socketserver.BaseRequestHandler):
        def handle(self):
            _handle_pg_client(self.request, con, con_lock)

    srv = _PGWireTCPServer((host, port), Handler)
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv


def main() -> int:
    parser = argparse.ArgumentParser(description="Expose DuckDB over a PostgreSQL Wire Protocol port")
    parser.add_argument("--db", default="analytics.duckdb", help="Path to DuckDB file (or :memory:)")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=5435)
    parser.add_argument("--read-only", action="store_true", help="Open DuckDB file in read-only mode")
    args = parser.parse_args()

    con = duckdb.connect(args.db, read_only=args.read_only)
    con_lock = threading.Lock()
    srv = start_pgwire_server(con, con_lock, args.host, args.port)
    print(f"[DuckDB PGWire] Listening on {args.host}:{args.port} (db={args.db})", flush=True)

    stop = threading.Event()
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    stop.wait()
    srv.shutdown()
    srv.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
