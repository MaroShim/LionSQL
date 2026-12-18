#!/usr/bin/env bash
# LionSQL Extended Operations & Security UAT Runner
# Tests production security guards, dirlock, 10k-row DROP COLUMN limit,
# RLS rules API, Export/Import roundtrip, Perf Wizard, Webhook delivery,
# and Daemon lifecycle (-d / -status / -stop).
#
# Usage:
#   ./scripts/uat_extended.sh
#   LIONSQL_BIN=./bin/lionsql ./scripts/uat_extended.sh

set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

BIN="${LIONSQL_BIN:-$REPO_ROOT/bin/lionsql-uat}"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/lionsql-ext-uat.XXXXXX")"
DATA_DIR="$WORK_DIR/data"
DAEMON_DIR="$WORK_DIR/daemon_data"
LOG_FILE="$WORK_DIR/server.log"

HTTP_PORT="${UAT_EXT_HTTP_PORT:-18092}"
PG_PORT="${UAT_EXT_PG_PORT:-15435}"
TDS_PORT="${UAT_EXT_TDS_PORT:-11435}"
HOOK_PORT="${UAT_EXT_HOOK_PORT:-18099}"
BASE_URL="http://127.0.0.1:$HTTP_PORT"

ADMIN_EMAIL="admin@lionsql.local"
ADMIN_PASS="ExtUat!2026#Pass"

SERVER_PID=""
HOOK_PID=""
PASS_COUNT=0
FAIL_COUNT=0
FAILED_STEPS=()

cleanup() {
    if [[ -n "$HOOK_PID" ]] && kill -0 "$HOOK_PID" 2>/dev/null; then
        kill -TERM "$HOOK_PID" 2>/dev/null || true
        wait "$HOOK_PID" 2>/dev/null || true
    fi
    if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
        kill -TERM "$SERVER_PID" 2>/dev/null || true
        wait "$SERVER_PID" 2>/dev/null || true
    fi
    if [[ -f "$DAEMON_DIR/lionsql.pid" ]]; then
        "$BIN" -dir "$DAEMON_DIR" -pidfile "$DAEMON_DIR/lionsql.pid" -stop >/dev/null 2>&1 || true
    fi
    rm -rf "$WORK_DIR"
}
trap cleanup EXIT

pass_step() {
    PASS_COUNT=$((PASS_COUNT + 1))
    printf "[PASS] %-45s %s\n" "$1" "${2:-}"
}

fail_step() {
    FAIL_COUNT=$((FAIL_COUNT + 1))
    FAILED_STEPS+=("$1 ($2)")
    printf "[FAIL] %-45s -- %s\n" "$1" "$2"
}

wait_for_health() {
    local url="$1"
    for _ in $(seq 1 40); do
        if curl -sf "$url/api/health" >/dev/null 2>&1; then
            return 0
        fi
        sleep 0.25
    done
    return 1
}

sql_ok() {
    local token="$1"
    local query="$2"
    local payload resp code body
    payload="$(python3 -c 'import json,sys; print(json.dumps({"query": sys.argv[1]}))' "$query")"
    resp="$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/sql" \
        -H "Content-Type: application/json" \
        -H "Authorization: Bearer $token" \
        -d "$payload")"
    code="$(echo "$resp" | tail -n 1)"
    body="$(echo "$resp" | sed '$d')"
    [[ "$code" == "200" ]] || return 1
    python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); sys.exit(0 if d.get("success", True) and not d.get("error") else 1)' <<<"$body" || return 1
    echo "$body"
}

echo "============================================================"
echo " LionSQL Extended Ops & Security UAT"
echo " Workdir: $WORK_DIR"
echo "============================================================"

if [[ -z "${LIONSQL_BIN:-}" ]] && [[ ! -x "$BIN" ]]; then
    echo "Building LionSQL binary ($BIN)..."
    go build -tags wiredtiger -buildvcs=false -o "$BIN" ./cmd/lionsql || exit 1
fi

# 1. Production Security Guard (PROD-SEC-1): 0.0.0.0 + default password must abort
if "$BIN" -dir "$WORK_DIR/sec_guard" -http "0.0.0.0:$((HTTP_PORT + 5))" -pg "" -tds "" -admin-pass "1234567890" >"$WORK_DIR/sec.log" 2>&1; then
    fail_step "EXT-01 Production Security Guard (PROD-SEC-1)" "server started with 0.0.0.0 and default password"
else
    if grep -qiE "Security Guard|Aborted|default" "$WORK_DIR/sec.log"; then
        pass_step "EXT-01 Production Security Guard (PROD-SEC-1)"
    else
        fail_step "EXT-01 Production Security Guard (PROD-SEC-1)" "exited non-zero without security guard message"
    fi
fi

# Start main test server
"$BIN" -dir "$DATA_DIR" -engine wiredtiger -http "127.0.0.1:$HTTP_PORT" -pg "127.0.0.1:$PG_PORT" -tds "127.0.0.1:$TDS_PORT" -admin-pass "$ADMIN_PASS" >"$LOG_FILE" 2>&1 &
SERVER_PID=$!
if ! wait_for_health "$BASE_URL"; then
    echo "Failed to start server"
    tail -n 20 "$LOG_FILE" || true
    exit 1
fi

TOKEN="$(curl -sf -X POST "$BASE_URL/api/auth/login" -H "Content-Type: application/json" -d "{\"email\":\"$ADMIN_EMAIL\",\"password\":\"$ADMIN_PASS\"}" | python3 -c 'import json,sys; print(json.loads(sys.stdin.read()).get("token",""))')"
if [[ -z "$TOKEN" ]]; then
    echo "Failed to obtain JWT token"
    exit 1
fi

# 2. Directory lock (dirlock): second process on same -dir must fail
if "$BIN" -dir "$DATA_DIR" -http "127.0.0.1:$((HTTP_PORT + 6))" -pg "" -tds "" -admin-pass "$ADMIN_PASS" >"$WORK_DIR/lock.log" 2>&1; then
    fail_step "EXT-02 Directory Lock (dirlock)" "second process opened locked data dir"
else
    pass_step "EXT-02 Directory Lock (dirlock)"
fi

# 3. 10,000+ row DROP COLUMN threshold guard (ErrDropColumnTooManyRows)
cat >"$WORK_DIR/bulk_drop_probe.go" <<'GO'
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

func main() {
	pgPort, pass := os.Args[1], os.Args[2]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://sa:%s@127.0.0.1:%s/master?sslmode=disable", pass, pgPort))
	if err != nil {
		fmt.Printf("CONN_ERR:%v\n", err)
		os.Exit(1)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE TABLE ext_10k (id INT PRIMARY KEY, extra INT);"); err != nil {
		fmt.Printf("DDL_ERR:%v\n", err)
		os.Exit(1)
	}
	batch := &pgx.Batch{}
	for i := 1; i <= 10005; i++ {
		batch.Queue("INSERT INTO ext_10k VALUES ($1, $2);", i, i)
		if i%1000 == 0 || i == 10005 {
			br := conn.SendBatch(ctx, batch)
			if err := br.Close(); err != nil {
				fmt.Printf("BATCH_ERR:%v\n", err)
				os.Exit(1)
			}
			batch = &pgx.Batch{}
		}
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE ext_10k DROP COLUMN extra;"); err == nil {
		fmt.Println("DROP_NOT_BLOCKED")
		os.Exit(1)
	}
	fmt.Println("DROP_BLOCKED_OK")
}
GO

if go run "$WORK_DIR/bulk_drop_probe.go" "$PG_PORT" "$ADMIN_PASS" 2>&1 | grep -q "DROP_BLOCKED_OK"; then
    pass_step "EXT-03 10,000-row DROP COLUMN guard"
else
    fail_step "EXT-03 10,000-row DROP COLUMN guard" "DROP COLUMN on 10,005 rows was not blocked"
fi

# 4. Row-Level Security (RLS) rules API
if sql_ok "$TOKEN" "CREATE TABLE ext_rls (id INT PRIMARY KEY, owner VARCHAR(30), val VARCHAR(30));" >/dev/null && \
   curl -sf -X PUT "$BASE_URL/api/tables/ext_rls/rules" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"list_rule":"owner = @auth.email","create_rule":"owner = @auth.email"}' >/dev/null && \
   curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/tables/ext_rls/rules" | grep -q "owner" && \
   curl -sf -X DELETE "$BASE_URL/api/tables/ext_rls/rules" -H "Authorization: Bearer $TOKEN" >/dev/null; then
    pass_step "EXT-04 Row-Level Security (RLS) rules API"
else
    fail_step "EXT-04 Row-Level Security (RLS) rules API" "RLS set/get/delete failed"
fi

# 5. Export & Import roundtrip (UTF-8 Korean)
if sql_ok "$TOKEN" "CREATE TABLE ext_io (id INT PRIMARY KEY, label VARCHAR(50)); INSERT INTO ext_io VALUES (1, '테스트_한글'), (2, 'alpha');" >/dev/null && \
   curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/tables/ext_io/export?format=json" >"$WORK_DIR/export.json" && \
   grep -q "테스트_한글" "$WORK_DIR/export.json" && \
   sql_ok "$TOKEN" "DELETE FROM ext_io;" >/dev/null && \
   curl -sf -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d @"$WORK_DIR/export.json" "$BASE_URL/api/tables/ext_io/import" >/dev/null && \
   sql_ok "$TOKEN" "SELECT label FROM ext_io WHERE id = 1;" | grep -q "테스트_한글"; then
    pass_step "EXT-05 Export/Import JSON roundtrip"
else
    fail_step "EXT-05 Export/Import JSON roundtrip" "export/import mismatch"
fi

# 6. Slow Query & Perf Wizard APIs
if curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/slow-queries" >/dev/null && \
   curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/admin/perf-wizard" >/dev/null && \
   curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/queries/active" >/dev/null; then
    pass_step "EXT-06 Slow Queries / Perf Wizard / Active Queries"
else
    fail_step "EXT-06 Slow Queries / Perf Wizard / Active Queries" "admin telemetry API failed"
fi

# 7. Webhook registration & live HTTP test delivery
HOOK_OUT="$WORK_DIR/hook_received.txt"
python3 - "$HOOK_PORT" "$HOOK_OUT" <<'PY' &
import http.server, sys
port, out_path = int(sys.argv[1]), sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(n).decode("utf-8", "replace")
        with open(out_path, "w") as f:
            f.write(body)
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"ok")
    def log_message(self, *args):
        pass
http.server.HTTPServer(("127.0.0.1", port), H).serve_forever()
PY
HOOK_PID=$!
sleep 0.3

WH_RESP="$(curl -sf -X POST "$BASE_URL/api/webhooks" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d "{\"name\":\"uat-hook\",\"url\":\"http://127.0.0.1:$HOOK_PORT/hook\",\"table\":\"ext_io\",\"events\":[\"INSERT\",\"UPDATE\"]}" || true)"
WH_ID="$(python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print(d.get("id",""))' <<<"$WH_RESP" 2>/dev/null || true)"
if [[ -n "$WH_ID" ]] && \
   curl -sf -X POST -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/webhooks/$WH_ID/test" >/dev/null && \
   sleep 0.3 && [[ -s "$HOOK_OUT" ]]; then
    pass_step "EXT-07 Webhook registration & live HTTP delivery"
else
    fail_step "EXT-07 Webhook registration & live HTTP delivery" "webhook delivery not observed ($WH_RESP)"
fi
kill -TERM "$HOOK_PID" 2>/dev/null || true
wait "$HOOK_PID" 2>/dev/null || true
HOOK_PID=""

# Stop main server cleanly before daemon lifecycle test
kill -TERM "$SERVER_PID" 2>/dev/null || true
wait "$SERVER_PID" 2>/dev/null || true
SERVER_PID=""

# 8. Daemon lifecycle (-d / -status / -stop)
if "$BIN" -d -dir "$DAEMON_DIR" -pidfile "$DAEMON_DIR/lionsql.pid" -logfile "$DAEMON_DIR/lionsql.log" -http "127.0.0.1:$((HTTP_PORT + 2))" -pg "127.0.0.1:$((PG_PORT + 2))" -tds "127.0.0.1:$((TDS_PORT + 2))" -admin-pass "$ADMIN_PASS" >/dev/null 2>&1 && \
   wait_for_health "http://127.0.0.1:$((HTTP_PORT + 2))" && \
   "$BIN" -dir "$DAEMON_DIR" -pidfile "$DAEMON_DIR/lionsql.pid" -status >/dev/null 2>&1 && \
   "$BIN" -dir "$DAEMON_DIR" -pidfile "$DAEMON_DIR/lionsql.pid" -stop >/dev/null 2>&1; then
    pass_step "EXT-08 Daemon lifecycle (-d / -status / -stop)"
else
    fail_step "EXT-08 Daemon lifecycle (-d / -status / -stop)" "daemon start/status/stop failed"
fi

echo "============================================================"
echo " Extended UAT Summary: PASS=$PASS_COUNT | FAIL=$FAIL_COUNT"
echo "============================================================"
if [[ $FAIL_COUNT -gt 0 ]]; then
    for item in "${FAILED_STEPS[@]}"; do
        echo "  - $item"
    done
    exit 1
fi
exit 0
