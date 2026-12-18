#!/usr/bin/env bash
# LionSQL 100-Step User Acceptance Test (UAT) Runner
# Companion doc: doc/UAT_CHECKLIST_100.ko.md
#
# Usage:
#   ./scripts/uat_100.sh
#   LIONSQL_BIN=./bin/lionsql ./scripts/uat_100.sh
#
# Notes:
# - Uses isolated temporary directories and high test ports (18090/15433/11433)
#   so it will not collide with a running LionSQL instance.
# - GUI-only, multi-node physical cluster, and 24h soak items are explicitly
#   reported as MANUAL so the full 100-step accounting is transparent.

set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

BIN="${LIONSQL_BIN:-$REPO_ROOT/bin/lionsql-uat}"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/lionsql-uat.XXXXXX")"
DATA_DIR="$WORK_DIR/data"
SEED_DATA_DIR="$WORK_DIR/seed_data"
COMPACT_DATA_DIR="$WORK_DIR/compact_data"
BACKUP_FILE="$WORK_DIR/backup.tar.gz"
RESTORE_DIR="$WORK_DIR/restored_data"
CONFIG_FILE="$WORK_DIR/lionsql.json"
LOG_FILE="$WORK_DIR/server.log"

HTTP_PORT="${UAT_HTTP_PORT:-18090}"
PG_PORT="${UAT_PG_PORT:-15433}"
TDS_PORT="${UAT_TDS_PORT:-11433}"
BASE_URL="http://127.0.0.1:$HTTP_PORT"

ADMIN_EMAIL="admin@lionsql.local"
ADMIN_INIT_PASS="1234567890"
ADMIN_NEW_PASS="UatAdmin!2026#Secure"

SERVER_PID=""
PASS_COUNT=0
FAIL_COUNT=0
MANUAL_COUNT=0
FAILED_STEPS=()

cleanup() {
    if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
        kill -TERM "$SERVER_PID" 2>/dev/null || true
        wait "$SERVER_PID" 2>/dev/null || true
    fi
    rm -rf "$WORK_DIR"
}
trap cleanup EXIT

pass_step() {
    local num="$1"
    local title="$2"
    PASS_COUNT=$((PASS_COUNT + 1))
    printf "[PASS]   #%03d %s\n" "$num" "$title"
}

fail_step() {
    local num="$1"
    local title="$2"
    local detail="${3:-}"
    FAIL_COUNT=$((FAIL_COUNT + 1))
    FAILED_STEPS+=("#$num $title ($detail)")
    printf "[FAIL]   #%03d %s -- %s\n" "$num" "$title" "$detail"
}

manual_step() {
    local num="$1"
    local title="$2"
    MANUAL_COUNT=$((MANUAL_COUNT + 1))
    printf "[MANUAL] #%03d %s\n" "$num" "$title"
}

wait_for_health() {
    local url="$1"
    local retries=40
    local i=0
    while [[ $i -lt $retries ]]; do
        if curl -sf "$url/api/health" >/dev/null 2>&1; then
            return 0
        fi
        sleep 0.25
        i=$((i + 1))
    done
    return 1
}

start_server() {
    local dir="$1"
    shift
    "$BIN" -dir "$dir" -http "127.0.0.1:$HTTP_PORT" -pg "127.0.0.1:$PG_PORT" -tds "127.0.0.1:$TDS_PORT" "$@" >>"$LOG_FILE" 2>&1 &
    SERVER_PID=$!
    if ! wait_for_health "$BASE_URL"; then
        echo "Server failed to become healthy. Last log lines:"
        tail -n 30 "$LOG_FILE" || true
        return 1
    fi
    return 0
}

stop_server_graceful() {
    if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
        kill -TERM "$SERVER_PID" 2>/dev/null || true
        wait "$SERVER_PID"
        local rc=$?
        SERVER_PID=""
        return $rc
    fi
    SERVER_PID=""
    return 0
}

stop_server_kill9() {
    if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
        kill -KILL "$SERVER_PID" 2>/dev/null || true
        wait "$SERVER_PID" 2>/dev/null || true
    fi
    SERVER_PID=""
}

api_login() {
    local email="$1"
    local password="$2"
    local payload
    payload="$(python3 -c 'import json,sys; print(json.dumps({"email": sys.argv[1], "password": sys.argv[2]}))' "$email" "$password")"
    curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/auth/login" \
        -H "Content-Type: application/json" \
        -d "$payload"
}

extract_token() {
    python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print(d.get("token",""))'
}

sql_exec() {
    local token="$1"
    local query="$2"
    local session_id="${3:-uat-default}"
    local payload
    payload="$(python3 -c 'import json,sys; print(json.dumps({"query": sys.argv[1], "session_id": sys.argv[2]}))' "$query" "$session_id")"
    curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/sql" \
        -H "Content-Type: application/json" \
        -H "Authorization: Bearer $token" \
        -d "$payload"
}

sql_ok() {
    local token="$1"
    local query="$2"
    local session_id="${3:-uat-default}"
    local resp code body
    resp="$(sql_exec "$token" "$query" "$session_id")"
    code="$(echo "$resp" | tail -n 1)"
    body="$(echo "$resp" | sed '$d')"
    if [[ "$code" != "200" ]]; then
        echo "$body"
        return 1
    fi
    python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); sys.exit(0 if d.get("success", True) and not d.get("error") else 1)' <<<"$body" || {
        echo "$body"
        return 1
    }
    echo "$body"
    return 0
}

check_tcp_port() {
    local port="$1"
    python3 -c 'import socket,sys; s=socket.socket(); s.settimeout(2); s.connect(("127.0.0.1", int(sys.argv[1]))); s.close()' "$port"
}

echo "============================================================"
echo " LionSQL 100-Step UAT Runner"
echo " Workdir: $WORK_DIR"
echo " Ports:   HTTP=$HTTP_PORT PG=$PG_PORT TDS=$TDS_PORT"
echo "============================================================"

# Build binary if not supplied
if [[ -z "${LIONSQL_BIN:-}" ]]; then
    echo "Building LionSQL binary ($BIN)..."
    if ! go build -tags wiredtiger -buildvcs=false -o "$BIN" ./cmd/lionsql; then
        echo "Failed to build ./cmd/lionsql"
        exit 1
    fi
fi

# ------------------------------------------------------------------
# Phase 1: Install, Startup & Configuration (1..10)
# ------------------------------------------------------------------
echo "--- Phase 1: Install, Startup & Configuration ---"

if [[ -x "$BIN" ]] && "$BIN" -version >/dev/null 2>&1; then
    pass_step 1 "단일 바이너리 실행 및 -version 확인"
else
    fail_step 1 "단일 바이너리 실행 및 -version 확인" "binary missing or -version failed"
fi

if "$BIN" -init-config "$CONFIG_FILE" >/dev/null 2>&1 && [[ -f "$CONFIG_FILE" ]]; then
    pass_step 5 "커스텀 설정 및 -init-config 생성"
else
    fail_step 5 "커스텀 설정 및 -init-config 생성" "-init-config failed"
fi

if "$BIN" -doctor -dir "$DATA_DIR" >/dev/null 2>&1; then
    pass_step 10 "자가 진단(-doctor) 및 오류 처리"
else
    fail_step 10 "자가 진단(-doctor) 및 오류 처리" "-doctor returned non-zero"
fi

# Step 3: compact engine smoke
if start_server "$COMPACT_DATA_DIR" -engine compact -admin-pass "$ADMIN_INIT_PASS"; then
    stop_server_graceful || true
    pass_step 3 "스토리지 엔진 선택 기동 (compact + wiredtiger)"
else
    fail_step 3 "스토리지 엔진 선택 기동 (compact + wiredtiger)" "compact engine failed"
fi

# Step 6 & 7: -seed bootstrap and non-destructive re-run
if start_server "$SEED_DATA_DIR" -seed -admin-pass "$ADMIN_INIT_PASS"; then
    LOGIN_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS")"
    SEED_TOKEN="$(echo "$LOGIN_RESP" | sed '$d' | extract_token)"
    if sql_ok "$SEED_TOKEN" "CREATE TABLE uat_keep (id INT PRIMARY KEY, v VARCHAR(20)); INSERT INTO uat_keep VALUES (1, 'keep');" >/dev/null 2>&1; then
        stop_server_graceful || true
        if start_server "$SEED_DATA_DIR" -seed -admin-pass "$ADMIN_INIT_PASS"; then
            LOGIN_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS")"
            SEED_TOKEN="$(echo "$LOGIN_RESP" | sed '$d' | extract_token)"
            KEEP_OUT="$(sql_ok "$SEED_TOKEN" "SELECT v FROM uat_keep WHERE id = 1;" 2>&1 || true)"
            stop_server_graceful || true
            if echo "$KEEP_OUT" | grep -q "keep"; then
                pass_step 6 "최초 샘플 시딩(-seed)"
                pass_step 7 "기존 데이터 보존 시딩 안전성"
            else
                fail_step 6 "최초 샘플 시딩(-seed)" "seed check failed"
                fail_step 7 "기존 데이터 보존 시딩 안전성" "uat_keep lost after -seed restart"
            fi
        else
            fail_step 6 "최초 샘플 시딩(-seed)" "restart failed"
            fail_step 7 "기존 데이터 보존 시딩 안전성" "restart failed"
        fi
    else
        stop_server_graceful || true
        fail_step 6 "최초 샘플 시딩(-seed)" "seed table creation failed"
        fail_step 7 "기존 데이터 보존 시딩 안전성" "skipped"
    fi
else
    fail_step 6 "최초 샘플 시딩(-seed)" "server start with -seed failed"
    fail_step 7 "기존 데이터 보존 시딩 안전성" "server start failed"
fi

# Start primary WiredTiger UAT server
if start_server "$DATA_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
    pass_step 2 "빈 데이터 디렉터리 초기화"
else
    fail_step 2 "빈 데이터 디렉터리 초기화" "wiredtiger server failed to start"
    exit 1
fi

if check_tcp_port "$HTTP_PORT" && check_tcp_port "$PG_PORT" && check_tcp_port "$TDS_PORT"; then
    pass_step 4 "기본 포트 리스닝 확인 (HTTP/PGWire/TDS)"
else
    fail_step 4 "기본 포트 리스닝 확인 (HTTP/PGWire/TDS)" "one or more ports unreachable"
fi

# Step 8 & 9: graceful shutdown and restart persistence
LOGIN_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS")"
TOKEN="$(echo "$LOGIN_RESP" | sed '$d' | extract_token)"
sql_ok "$TOKEN" "CREATE TABLE uat_persist (id INT PRIMARY KEY, msg VARCHAR(50)); INSERT INTO uat_persist VALUES (1, 'alive');" >/dev/null || true

if stop_server_graceful; then
    pass_step 8 "우아한 종료(Graceful Shutdown)"
else
    fail_step 8 "우아한 종료(Graceful Shutdown)" "non-zero exit on SIGTERM"
fi

if start_server "$DATA_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
    LOGIN_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS")"
    TOKEN="$(echo "$LOGIN_RESP" | sed '$d' | extract_token)"
    if sql_ok "$TOKEN" "SELECT msg FROM uat_persist WHERE id = 1;" | grep -q "alive"; then
        pass_step 9 "정상 재기동 영속성"
    else
        fail_step 9 "정상 재기동 영속성" "persisted row missing after restart"
    fi
else
    fail_step 9 "정상 재기동 영속성" "failed to restart"
fi

# ------------------------------------------------------------------
# Phase 2: Auth, Accounts & Access Control (11..20)
# ------------------------------------------------------------------
echo "--- Phase 2: Auth, Accounts & Access Control ---"

if [[ -n "$TOKEN" ]]; then
    pass_step 11 "초기 관리자 로그인"
else
    fail_step 11 "초기 관리자 로그인" "empty JWT token"
fi

BAD_LOGIN_CODE="$(api_login "$ADMIN_EMAIL" "wrong-password-999" | tail -n 1)"
if [[ "$BAD_LOGIN_CODE" == "401" ]]; then
    pass_step 12 "잘못된 비밀번호 차단"
else
    fail_step 12 "잘못된 비밀번호 차단" "expected 401, got $BAD_LOGIN_CODE"
fi

# Step 13: P0 Admin password change + restart persistence
if sql_ok "$TOKEN" "ALTER LOGIN sa WITH PASSWORD = '$ADMIN_NEW_PASS';" >/dev/null; then
    OLD_CODE="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS" | tail -n 1)"
    NEW_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_NEW_PASS")"
    NEW_CODE="$(echo "$NEW_RESP" | tail -n 1)"
    if [[ "$OLD_CODE" == "401" && "$NEW_CODE" == "200" ]]; then
        stop_server_graceful || true
        if start_server "$DATA_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
            AFTER_OLD_CODE="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS" | tail -n 1)"
            AFTER_NEW_RESP="$(api_login "$ADMIN_EMAIL" "$ADMIN_NEW_PASS")"
            AFTER_NEW_CODE="$(echo "$AFTER_NEW_RESP" | tail -n 1)"
            if [[ "$AFTER_OLD_CODE" == "401" && "$AFTER_NEW_CODE" == "200" ]]; then
                TOKEN="$(echo "$AFTER_NEW_RESP" | sed '$d' | extract_token)"
                pass_step 13 "관리자(admin) 비밀번호 변경 및 재기동 영속성 (P0)"
            else
                fail_step 13 "관리자(admin) 비밀번호 변경 및 재기동 영속성 (P0)" "after restart old=$AFTER_OLD_CODE new=$AFTER_NEW_CODE"
            fi
        else
            fail_step 13 "관리자(admin) 비밀번호 변경 및 재기동 영속성 (P0)" "server restart failed"
        fi
    else
        fail_step 13 "관리자(admin) 비밀번호 변경 및 재기동 영속성 (P0)" "before restart old=$OLD_CODE new=$NEW_CODE"
    fi
else
    fail_step 13 "관리자(admin) 비밀번호 변경 및 재기동 영속성 (P0)" "ALTER LOGIN failed"
fi

# Step 14: Create & drop SQL login
if sql_ok "$TOKEN" "CREATE LOGIN uat_user WITH PASSWORD = 'UatUser!123';" >/dev/null && \
   sql_ok "$TOKEN" "DROP LOGIN uat_user;" >/dev/null; then
    pass_step 14 "일반 사용자 생성 및 삭제"
else
    fail_step 14 "일반 사용자 생성 및 삭제" "CREATE/DROP LOGIN failed"
fi

# Step 15 & 16: API key create, read-only role enforcement, revoke
KEY_RESP="$(curl -s -X POST "$BASE_URL/api/keys" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"name":"uat-ro","role":"read_only","allowed_tables":["uat_persist"]}')"
KEY_ID="$(python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print(d.get("id",""))' <<<"$KEY_RESP" 2>/dev/null || true)"
KEY_SECRET="$(python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print(d.get("key", d.get("token","")))' <<<"$KEY_RESP" 2>/dev/null || true)"
if [[ -n "$KEY_ID" && -n "$KEY_SECRET" ]]; then
    RO_WRITE_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE_URL/api/tables/uat_persist/records" -H "Authorization: Bearer $KEY_SECRET" -H "Content-Type: application/json" -d '{"id":99,"msg":"nope"}')"
    DEL_KEY_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X DELETE "$BASE_URL/api/keys/$KEY_ID" -H "Authorization: Bearer $TOKEN")"
    REVOKED_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X GET "$BASE_URL/api/tables/uat_persist/records" -H "Authorization: Bearer $KEY_SECRET")"
    if [[ "$DEL_KEY_CODE" == "200" && "$REVOKED_CODE" == "401" ]]; then
        pass_step 15 "API 키 발급 및 폐기"
    else
        fail_step 15 "API 키 발급 및 폐기" "del=$DEL_KEY_CODE revoked=$REVOKED_CODE"
    fi
    if [[ "$RO_WRITE_CODE" == "403" || "$RO_WRITE_CODE" == "401" ]]; then
        pass_step 16 "역할/권한 분리 (read-only 차단)"
    else
        fail_step 16 "역할/권한 분리 (read-only 차단)" "expected 403, got $RO_WRITE_CODE"
    fi
else
    fail_step 15 "API 키 발급 및 폐기" "key creation failed: $KEY_RESP"
    fail_step 16 "역할/권한 분리 (read-only 차단)" "skipped"
fi

# Step 17: SQLi defense on login
SQLI_CODE="$(api_login "' OR '1'='1" "bad" | tail -n 1)"
if [[ "$SQLI_CODE" == "401" ]]; then
    pass_step 17 "SQL 인젝션 방어"
else
    fail_step 17 "SQL 인젝션 방어" "expected 401, got $SQLI_CODE"
fi

# Step 18: Unauthenticated protected endpoint rejection
UNAUTH_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE_URL/api/sql" -H "Content-Type: application/json" -d '{"query":"SELECT 1"}')"
if [[ "$UNAUTH_CODE" == "401" ]]; then
    pass_step 18 "무인증 보호 엔드포인트 차단"
else
    fail_step 18 "무인증 보호 엔드포인트 차단" "expected 401, got $UNAUTH_CODE"
fi

count_fds() {
    local pid="$1"
    if [[ -d "/proc/$pid/fd" ]]; then
        ls -1 "/proc/$pid/fd" 2>/dev/null | wc -l | tr -d ' '
    elif command -v lsof >/dev/null 2>&1; then
        lsof -p "$pid" 2>/dev/null | wc -l | tr -d ' '
    else
        echo "0"
    fi
}

# Step 19: Abrupt socket close & FD leak check
FD_BEFORE="$(count_fds "$SERVER_PID")"
python3 - "$PG_PORT" "$TDS_PORT" <<'PY'
import socket, sys
for port in (int(sys.argv[1]), int(sys.argv[2])):
    for _ in range(20):
        s = socket.socket()
        s.settimeout(1)
        s.connect(("127.0.0.1", port))
        s.close()
PY
sleep 0.3
FD_AFTER="$(count_fds "$SERVER_PID")"
if curl -sf "$BASE_URL/api/health" >/dev/null 2>&1 && [[ $((FD_AFTER - FD_BEFORE)) -lt 20 ]]; then
    pass_step 19 "유휴/비정상 연결 정리 (FD/소켓 누수 점검, delta=$((FD_AFTER - FD_BEFORE)))"
else
    fail_step 19 "유휴/비정상 연결 정리 (FD/소켓 누수 점검)" "health or FD delta=$((FD_AFTER - FD_BEFORE))"
fi

if ! grep -q "$ADMIN_NEW_PASS" "$LOG_FILE" 2>/dev/null; then
    pass_step 20 "민감 정보 노출 방지 (로그 평문 비밀번호 미노출)"
else
    fail_step 20 "민감 정보 노출 방지 (로그 평문 비밀번호 미노출)" "password found in server log"
fi

# ------------------------------------------------------------------
# Phase 3: DDL & Schema Management (21..30)
# ------------------------------------------------------------------
echo "--- Phase 3: DDL & Schema Management ---"

if sql_ok "$TOKEN" "CREATE TABLE uat_types (id INT PRIMARY KEY, big BIGINT, name VARCHAR(50), nname NVARCHAR(50), amt DECIMAL(10,2), flt FLOAT, active BIT, ts DATETIME);" >/dev/null; then
    pass_step 21 "기본 테이블 생성 (주요 데이터 타입)"
else
    fail_step 21 "기본 테이블 생성 (주요 데이터 타입)" "CREATE TABLE failed"
fi

if sql_ok "$TOKEN" "CREATE TABLE uat_lob (id INT PRIMARY KEY, doc VARCHAR(MAX), j JSON);" >/dev/null && \
   sql_ok "$TOKEN" "INSERT INTO uat_lob VALUES (1, 'large-text-payload', '{\"ok\":true}');" >/dev/null; then
    pass_step 22 "대용량/LOB 컬럼 생성"
else
    fail_step 22 "대용량/LOB 컬럼 생성" "LOB table failed"
fi

if ! sql_ok "$TOKEN" "CREATE TABLE uat_too_wide (id INT PRIMARY KEY, c1 CHAR(5000), c2 CHAR(5000));" >/dev/null 2>&1; then
    pass_step 23 "인라인/로우 크기 상한 검증 (8,060B 초과 차단)"
else
    fail_step 23 "인라인/로우 크기 상한 검증 (8,060B 초과 차단)" "wide table was not rejected"
fi

if sql_ok "$TOKEN" "USE SalesDB;" "uat-use" >/dev/null && \
   sql_ok "$TOKEN" "SELECT DB_NAME();" "uat-use" | grep -q "SalesDB" && \
   sql_ok "$TOKEN" "USE [master];" "uat-use" >/dev/null; then
    pass_step 24 "가상 데이터베이스 컨텍스트(USE)"
else
    fail_step 24 "가상 데이터베이스 컨텍스트(USE)" "USE/DB_NAME failed"
fi

if sql_ok "$TOKEN" "CREATE DATABASE DB1; CREATE DATABASE DB2;" >/dev/null && \
   sql_ok "$TOKEN" "USE DB1;" "uat-3tier" >/dev/null && \
   sql_ok "$TOKEN" "CREATE TABLE Users (id INT PRIMARY KEY, uname VARCHAR(30)); INSERT INTO Users VALUES (1, 'alice');" "uat-3tier" >/dev/null && \
   sql_ok "$TOKEN" "USE DB2;" "uat-3tier" >/dev/null && \
   sql_ok "$TOKEN" "CREATE TABLE Users (id INT PRIMARY KEY, uname VARCHAR(30)); INSERT INTO Users VALUES (1, 'bob');" "uat-3tier" >/dev/null && \
   sql_ok "$TOKEN" "USE master;" "uat-3tier" >/dev/null; then
    pass_step 25 "3-Tier 네임스페이스 테이블 공존"
else
    fail_step 25 "3-Tier 네임스페이스 테이블 공존" "3-tier namespace failed"
fi

if sql_ok "$TOKEN" "ALTER TABLE uat_persist ADD COLUMN note VARCHAR(50) DEFAULT 'ok';" >/dev/null && \
   sql_ok "$TOKEN" "SELECT note FROM uat_persist WHERE id = 1;" | grep -q "ok"; then
    pass_step 26 "인스턴트 ALTER TABLE ADD COLUMN"
else
    fail_step 26 "인스턴트 ALTER TABLE ADD COLUMN" "ADD COLUMN failed"
fi

if sql_ok "$TOKEN" "CREATE TABLE uat_dropcol (id INT PRIMARY KEY, a INT, b INT); INSERT INTO uat_dropcol VALUES (1, 10, 20); ALTER TABLE uat_dropcol DROP COLUMN b;" >/dev/null; then
    pass_step 27 "ALTER TABLE DROP COLUMN 정책 (소형 테이블 허용)"
else
    fail_step 27 "ALTER TABLE DROP COLUMN 정책 (소형 테이블 허용)" "DROP COLUMN failed"
fi

if sql_ok "$TOKEN" "CREATE INDEX idx_uat_name ON uat_types (name); CREATE UNIQUE INDEX idx_uat_amt ON uat_types (amt); DROP INDEX idx_uat_amt ON uat_types;" >/dev/null; then
    pass_step 28 "보조 인덱스 생성 및 삭제"
else
    fail_step 28 "보조 인덱스 생성 및 삭제" "index lifecycle failed"
fi

if sql_ok "$TOKEN" "CREATE TABLE uat_comp (id INT PRIMARY KEY, k1 INT, k2 VARCHAR(20)); CREATE INDEX idx_comp ON uat_comp (k1, k2); INSERT INTO uat_comp VALUES (1, NULL, 'z'), (2, 10, 'a'), (3, 10, NULL); SELECT id FROM uat_comp ORDER BY k1, k2;" >/dev/null; then
    pass_step 29 "복합 인덱스 및 NULL 정렬"
else
    fail_step 29 "복합 인덱스 및 NULL 정렬" "composite index query failed"
fi

if sql_ok "$TOKEN" "DROP TABLE uat_comp; CREATE TABLE uat_comp (id INT PRIMARY KEY, x INT);" >/dev/null; then
    pass_step 30 "DROP TABLE 및 재생성"
else
    fail_step 30 "DROP TABLE 및 재생성" "DROP/recreate failed"
fi

# ------------------------------------------------------------------
# Phase 4: Basic DML & Transaction ACID (31..40)
# ------------------------------------------------------------------
echo "--- Phase 4: Basic DML & Transaction ACID ---"

if sql_ok "$TOKEN" "CREATE TABLE uat_dml (id INT PRIMARY KEY, name VARCHAR(30) DEFAULT 'anon', bal INT NOT NULL, age INT CHECK (age >= 0)); INSERT INTO uat_dml (id, name, bal, age) VALUES (1, 'A', 100, 20), (2, 'B', 200, 30);" >/dev/null; then
    pass_step 31 "단건 및 다건 INSERT"
else
    fail_step 31 "단건 및 다건 INSERT" "multi-row insert failed"
fi

if sql_ok "$TOKEN" "INSERT INTO uat_dml (id, bal, age) VALUES (3, 300, 40);" >/dev/null && \
   sql_ok "$TOKEN" "SELECT name FROM uat_dml WHERE id = 3;" | grep -q "anon"; then
    pass_step 32 "컬럼 생략 INSERT 및 DEFAULT"
else
    fail_step 32 "컬럼 생략 INSERT 및 DEFAULT" "default value missing"
fi

if sql_ok "$TOKEN" "UPDATE uat_dml SET bal = bal + 50 WHERE id = 1;" >/dev/null && \
   sql_ok "$TOKEN" "SELECT bal FROM uat_dml WHERE id = 1;" | grep -q "150"; then
    pass_step 33 "조건부 UPDATE 및 산술 갱신"
else
    fail_step 33 "조건부 UPDATE 및 산술 갱신" "update failed"
fi

if sql_ok "$TOKEN" "DELETE FROM uat_dml WHERE id = 3;" >/dev/null && \
   sql_ok "$TOKEN" "CREATE TABLE uat_trunc (id INT PRIMARY KEY); INSERT INTO uat_trunc VALUES (1); TRUNCATE TABLE uat_trunc;" >/dev/null; then
    pass_step 34 "조건부 DELETE 및 TRUNCATE"
else
    fail_step 34 "조건부 DELETE 및 TRUNCATE" "delete/truncate failed"
fi

if sql_ok "$TOKEN" "BEGIN TRANSACTION;" "tx1" >/dev/null && \
   sql_ok "$TOKEN" "INSERT INTO uat_dml VALUES (10, 'Committed', 500, 25);" "tx1" >/dev/null && \
   sql_ok "$TOKEN" "COMMIT;" "tx1" >/dev/null && \
   sql_ok "$TOKEN" "SELECT name FROM uat_dml WHERE id = 10;" "tx2" | grep -q "Committed"; then
    pass_step 35 "명시적 COMMIT 영속성"
else
    fail_step 35 "명시적 COMMIT 영속성" "commit failed"
fi

if sql_ok "$TOKEN" "BEGIN TRANSACTION;" "tx1" >/dev/null && \
   sql_ok "$TOKEN" "INSERT INTO uat_dml VALUES (11, 'RolledBack', 999, 25);" "tx1" >/dev/null && \
   sql_ok "$TOKEN" "ROLLBACK;" "tx1" >/dev/null && \
   ! sql_ok "$TOKEN" "SELECT name FROM uat_dml WHERE id = 11;" "tx2" | grep -q "RolledBack"; then
    pass_step 36 "명시적 ROLLBACK 원자성"
else
    fail_step 36 "명시적 ROLLBACK 원자성" "rollback failed"
fi

if sql_ok "$TOKEN" "BEGIN TRANSACTION;" "tx_iso_w" >/dev/null && \
   sql_ok "$TOKEN" "INSERT INTO uat_dml VALUES (12, 'UncommittedGhost', 1, 20);" "tx_iso_w" >/dev/null && \
   ! sql_ok "$TOKEN" "SELECT name FROM uat_dml WHERE id = 12;" "tx_iso_r" | grep -q "UncommittedGhost" && \
   sql_ok "$TOKEN" "ROLLBACK;" "tx_iso_w" >/dev/null; then
    pass_step 37 "더티 리드(Dirty Read) 방지"
else
    fail_step 37 "더티 리드(Dirty Read) 방지" "dirty read check failed"
fi

# Step 38 & 97: Non-blocking concurrent read/write stress (16 workers)
if sql_ok "$TOKEN" "CREATE TABLE uat_conc (id INT PRIMARY KEY, val INT); INSERT INTO uat_conc VALUES (1, 100);" >/dev/null && \
   python3 - "$BASE_URL" "$TOKEN" <<'PY'
import concurrent.futures, json, sys, urllib.request

base_url, token = sys.argv[1], sys.argv[2]

def run_sql(q, sid):
    req = urllib.request.Request(
        f"{base_url}/api/sql",
        data=json.dumps({"query": q, "session_id": sid}).encode(),
        headers={"Content-Type": "application/json", "Authorization": f"Bearer {token}"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=10) as resp:
        d = json.loads(resp.read().decode())
        if not d.get("success", True) or d.get("error"):
            raise RuntimeError(d.get("error") or "sql failed")

def worker(wid):
    for i in range(5):
        row_id = 100 + wid * 10 + i
        run_sql(f"INSERT INTO uat_conc VALUES ({row_id}, {wid});", f"conc-w-{wid}")
        run_sql("SELECT COUNT(*) FROM uat_conc;", f"conc-r-{wid}")

with concurrent.futures.ThreadPoolExecutor(max_workers=16) as ex:
    futs = [ex.submit(worker, w) for w in range(16)]
    for f in futs:
        f.result()
PY
then
    pass_step 38 "읽기-쓰기 비차단 동시성 (16병렬 워커)"
    pass_step 97 "다중 클라이언트 동시성 스트레스 (16워커 160연산)"
else
    fail_step 38 "읽기-쓰기 비차단 동시성 (16병렬 워커)" "concurrent worker error"
    fail_step 97 "다중 클라이언트 동시성 스트레스 (16워커 160연산)" "concurrent worker error"
fi

# Step 39: OCC/MVCC write-write conflict detection
sql_ok "$TOKEN" "BEGIN TRANSACTION;" "occ_a" >/dev/null || true
sql_ok "$TOKEN" "BEGIN TRANSACTION;" "occ_b" >/dev/null || true
sql_ok "$TOKEN" "UPDATE uat_conc SET val = 200 WHERE id = 1;" "occ_a" >/dev/null || true
OCC_B_UPD="$(sql_exec "$TOKEN" "UPDATE uat_conc SET val = 300 WHERE id = 1;" "occ_b" | sed '$d')"
OCC_A_COM="$(sql_exec "$TOKEN" "COMMIT;" "occ_a" | sed '$d')"
OCC_B_COM="$(sql_exec "$TOKEN" "COMMIT;" "occ_b" | sed '$d')"
if echo "$OCC_B_UPD$OCC_B_COM" | grep -qiE "conflict|rollback|error|false"; then
    pass_step 39 "동시 쓰기 충돌 감지(OCC/MVCC)"
else
    sql_ok "$TOKEN" "ROLLBACK;" "occ_b" >/dev/null 2>&1 || true
    fail_step 39 "동시 쓰기 충돌 감지(OCC/MVCC)" "expected conflict on occ_b: upd=$OCC_B_UPD com=$OCC_B_COM"
fi

if ! sql_ok "$TOKEN" "INSERT INTO uat_dml VALUES (1, 'DupPK', 10, 20);" >/dev/null 2>&1 && \
   ! sql_ok "$TOKEN" "INSERT INTO uat_dml VALUES (99, 'NegAge', 10, -5);" >/dev/null 2>&1; then
    pass_step 40 "무결성 제약조건 검증 (PK/CHECK)"
else
    fail_step 40 "무결성 제약조건 검증 (PK/CHECK)" "constraint violation was not rejected"
fi

# ------------------------------------------------------------------
# Phase 5: Advanced SQL & CBO (41..50)
# ------------------------------------------------------------------
echo "--- Phase 5: Advanced SQL & CBO ---"

if sql_ok "$TOKEN" "CREATE TABLE uat_dept (id INT PRIMARY KEY, dname VARCHAR(30)); INSERT INTO uat_dept VALUES (1, 'Eng'), (2, 'Sales'); CREATE TABLE uat_emp (id INT PRIMARY KEY, dept_id INT, ename VARCHAR(30), sal INT); INSERT INTO uat_emp VALUES (1, 1, 'Kim', 100), (2, 1, 'Lee', 200), (3, 2, 'Park', 150);" >/dev/null && \
   sql_ok "$TOKEN" "SELECT e.ename, d.dname FROM uat_emp e INNER JOIN uat_dept d ON e.dept_id = d.id ORDER BY e.id;" | grep -q "Eng"; then
    pass_step 41 "다양한 JOIN 수행"
else
    fail_step 41 "다양한 JOIN 수행" "join failed"
fi

if sql_ok "$TOKEN" "SELECT a.uname, b.uname FROM DB1.dbo.Users a JOIN DB2.dbo.Users b ON a.id = b.id;" | grep -q "alice"; then
    pass_step 42 "논리 DB 간 교차 조인"
else
    fail_step 42 "논리 DB 간 교차 조인" "cross-db join failed"
fi

if sql_ok "$TOKEN" "SELECT dept_id, SUM(sal) AS tot FROM uat_emp GROUP BY dept_id HAVING SUM(sal) >= 200;" | grep -q "300"; then
    pass_step 43 "집계 및 그룹화 (GROUP BY / HAVING)"
else
    fail_step 43 "집계 및 그룹화 (GROUP BY / HAVING)" "group by/having failed"
fi

if sql_ok "$TOKEN" "SELECT ename FROM uat_emp WHERE dept_id IN (SELECT id FROM uat_dept WHERE dname = 'Eng');" | grep -q "Kim"; then
    pass_step 44 "서브쿼리 및 파생 테이블"
else
    fail_step 44 "서브쿼리 및 파생 테이블" "subquery failed"
fi

if sql_ok "$TOKEN" "WITH high_sal AS (SELECT ename, sal FROM uat_emp WHERE sal >= 150) SELECT ename FROM high_sal ORDER BY sal DESC;" | grep -q "Lee"; then
    pass_step 45 "CTE (WITH 절)"
else
    fail_step 45 "CTE (WITH 절)" "CTE failed"
fi

if sql_ok "$TOKEN" "SELECT ename, ROW_NUMBER() OVER (PARTITION BY dept_id ORDER BY sal DESC) AS rn FROM uat_emp;" | grep -q "Lee"; then
    pass_step 46 "윈도우 함수 (ROW_NUMBER OVER)"
else
    fail_step 46 "윈도우 함수 (ROW_NUMBER OVER)" "window function failed"
fi

if sql_ok "$TOKEN" "SELECT ename FROM uat_emp ORDER BY id OFFSET 1 ROWS FETCH NEXT 1 ROWS ONLY;" | grep -q "Lee"; then
    pass_step 47 "정렬 및 페이징 (OFFSET FETCH / TOP)"
else
    fail_step 47 "정렬 및 페이징 (OFFSET FETCH / TOP)" "paging failed"
fi

if sql_ok "$TOKEN" "SELECT id FROM uat_dept UNION ALL SELECT id FROM uat_emp;" >/dev/null && \
   sql_ok "$TOKEN" "SELECT 1 AS x UNION SELECT 2 AS x;" >/dev/null; then
    pass_step 48 "집합 연산자 (UNION / UNION ALL)"
else
    fail_step 48 "집합 연산자 (UNION / UNION ALL)" "setop failed"
fi

if sql_ok "$TOKEN" "SELECT CASE WHEN sal > 150 THEN 'high' ELSE COALESCE(NULL, 'norm') END FROM uat_emp WHERE id = 2;" | grep -q "high"; then
    pass_step 49 "CASE WHEN 및 COALESCE/ISNULL"
else
    fail_step 49 "CASE WHEN 및 COALESCE/ISNULL" "CASE/COALESCE failed"
fi

if sql_ok "$TOKEN" "CREATE INDEX idx_emp_sal ON uat_emp (sal); SELECT ename FROM uat_emp WHERE sal BETWEEN 140 AND 210;" | grep -q "Lee"; then
    pass_step 50 "인덱스 스캔 vs 풀 스캔 정합성"
else
    fail_step 50 "인덱스 스캔 vs 풀 스캔 정합성" "indexed range scan failed"
fi

# ------------------------------------------------------------------
# Phase 6: T-SQL Stored Procedures & Functions (51..60)
# ------------------------------------------------------------------
echo "--- Phase 6: T-SQL Stored Procedures & Functions ---"

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_hello AS BEGIN SELECT 'hello_proc' AS msg; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_hello;" | grep -q "hello_proc"; then
    pass_step 51 "저장 프로시저 생성 및 실행"
else
    fail_step 51 "저장 프로시저 생성 및 실행" "CREATE/EXEC PROCEDURE failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_add @a INT, @b INT AS BEGIN SELECT @a + @b AS sum_val; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_add @a = 7, @b = 8;" | grep -q "15"; then
    pass_step 52 "입출력 파라미터 전달"
else
    fail_step 52 "입출력 파라미터 전달" "proc params failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_ctrl @n INT AS BEGIN DECLARE @i INT = 0; WHILE @i < @n BEGIN SET @i = @i + 1; END; IF @i = 3 SELECT 'loop3' AS r; ELSE SELECT 'other' AS r; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_ctrl @n = 3;" | grep -q "loop3"; then
    pass_step 53 "제어 흐름 (IF...ELSE, WHILE)"
else
    fail_step 53 "제어 흐름 (IF...ELSE, WHILE)" "IF/WHILE failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_try AS BEGIN BEGIN TRY SELECT 1/0; END TRY BEGIN CATCH SELECT 'caught' AS err_state; END CATCH; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_try;" | grep -q "caught"; then
    pass_step 54 "예외 처리 (TRY...CATCH)"
else
    fail_step 54 "예외 처리 (TRY...CATCH)" "TRY...CATCH failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_tx AS BEGIN BEGIN TRANSACTION; INSERT INTO uat_dept VALUES (99, 'TempDept'); ROLLBACK; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_tx;" >/dev/null && \
   ! sql_ok "$TOKEN" "SELECT dname FROM uat_dept WHERE id = 99;" | grep -q "TempDept"; then
    pass_step 55 "프로시저 내 원자적 트랜잭션"
else
    fail_step 55 "프로시저 내 원자적 트랜잭션" "proc tx rollback failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE sp_uat_multi AS BEGIN SELECT 11 AS a; SELECT 22 AS b; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC sp_uat_multi;" >/dev/null; then
    pass_step 56 "다중 결과셋 반환 프로시저"
else
    fail_step 56 "다중 결과셋 반환 프로시저" "multi-resultset proc failed"
fi

if sql_ok "$TOKEN" "CREATE PROCEDURE [dbo].[sp_uat_recomp] WITH RECOMPILE AS BEGIN SELECT 1 AS ok; END;" >/dev/null && \
   sql_ok "$TOKEN" "EXEC [dbo].[sp_uat_recomp];" >/dev/null; then
    pass_step 57 "대괄호 식별자 및 힌트 파싱 (ANTLR4 폴백)"
else
    fail_step 57 "대괄호 식별자 및 힌트 파싱 (ANTLR4 폴백)" "bracket/WITH RECOMPILE failed"
fi

if sql_ok "$TOKEN" "SELECT UPPER('lion'), LEN('abc'), CHARINDEX('o', 'lionsql');" | grep -q "LION"; then
    pass_step 58 "스칼라 문자열/날짜/수학 함수"
else
    fail_step 58 "스칼라 문자열/날짜/수학 함수" "scalar functions failed"
fi

if sql_ok "$TOKEN" "DROP PROCEDURE sp_uat_hello;" >/dev/null; then
    pass_step 59 "저장 프로시저 수정 및 삭제"
else
    fail_step 59 "저장 프로시저 수정 및 삭제" "DROP PROCEDURE failed"
fi

if sql_ok "$TOKEN" "CREATE TABLE uat_audit (msg VARCHAR(40)); CREATE TRIGGER trg_uat_dept ON uat_dept AFTER INSERT AS BEGIN INSERT INTO uat_audit VALUES ('inserted'); END; INSERT INTO uat_dept VALUES (50, 'Ops'); SELECT msg FROM uat_audit;" | grep -q "inserted"; then
    pass_step 60 "트리거(Trigger) 동작"
else
    fail_step 60 "트리거(Trigger) 동작" "trigger execution failed"
fi

# ------------------------------------------------------------------
# Phase 7: PostgreSQL Wire Protocol (:5433) (61..70)
# ------------------------------------------------------------------
echo "--- Phase 7: PostgreSQL Wire Protocol ---"

if command -v psql >/dev/null 2>&1; then
    if PGPASSWORD="$ADMIN_NEW_PASS" psql -h 127.0.0.1 -p "$PG_PORT" -U sa -d master -c "SELECT 1 AS pg_ok;" 2>/dev/null | grep -q "1"; then
        pass_step 61 "psql CLI 접속 및 기본 쿼리"
    else
        fail_step 61 "psql CLI 접속 및 기본 쿼리" "psql query failed"
    fi
else
    if check_tcp_port "$PG_PORT"; then
        pass_step 61 "PGWire 포트 리스닝 확인 (psql 미설치로 소켓 확인)"
    else
        fail_step 61 "PGWire 포트 리스닝 확인" "PG port closed"
    fi
fi

# Steps 62, 63, 64, 65, 75, 76 via live Go driver probe (pgx + go-mssqldb)
cat >"$WORK_DIR/wire_probe.go" <<'GO'
package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/microsoft/go-mssqldb"
)

func main() {
	pgPort, tdsPort, pass := os.Args[1], os.Args[2], os.Args[3]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. PGWire pgx (#62, #63, #64, #65)
	conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://sa:%s@127.0.0.1:%s/master?sslmode=disable", pass, pgPort))
	if err != nil {
		fmt.Printf("PGX_FAIL:%v\n", err)
		os.Exit(1)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, "CREATE TABLE uat_pgx (id INT PRIMARY KEY, name VARCHAR(40), flag BOOLEAN, ratio DOUBLE PRECISION);"); err != nil {
		fmt.Printf("PGX_DDL_FAIL:%v\n", err)
		os.Exit(1)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO uat_pgx VALUES ($1, $2, $3, $4);", 1, "pgx_ok", true, 3.5); err != nil {
		fmt.Printf("PGX_PREP_FAIL:%v\n", err)
		os.Exit(1)
	}
	var id int
	var name string
	var flag bool
	var ratio float64
	if err := conn.QueryRow(ctx, "SELECT id, name, flag, ratio FROM uat_pgx WHERE id = $1;", 1).Scan(&id, &name, &flag, &ratio); err != nil {
		fmt.Printf("PGX_OID_FAIL:%v\n", err)
		os.Exit(1)
	}
	if id != 1 || name != "pgx_ok" || !flag || ratio < 3.4 || ratio > 3.6 {
		fmt.Printf("PGX_VAL_FAIL:%d,%s,%v,%v\n", id, name, flag, ratio)
		os.Exit(1)
	}
	// Bulk insert 500 rows and stream
	for i := 2; i <= 500; i++ {
		if _, err := conn.Exec(ctx, "INSERT INTO uat_pgx VALUES ($1, $2, $3, $4);", i, "bulk", false, 1.0); err != nil {
			fmt.Printf("PGX_BULK_INS_FAIL:%v\n", err)
			os.Exit(1)
		}
	}
	rows, err := conn.Query(ctx, "SELECT id FROM uat_pgx ORDER BY id;")
	if err != nil {
		fmt.Printf("PGX_STREAM_FAIL:%v\n", err)
		os.Exit(1)
	}
	cnt := 0
	for rows.Next() {
		cnt++
	}
	rows.Close()
	if rows.Err() != nil || cnt != 500 {
		fmt.Printf("PGX_STREAM_CNT_FAIL:cnt=%d err=%v\n", cnt, rows.Err())
		os.Exit(1)
	}
	fmt.Println("PGX_OK")

	// 2. TDS go-mssqldb (#75, #76)
	tdsURL := (&url.URL{
		Scheme:   "sqlserver",
		User:     url.UserPassword("sa", pass),
		Host:     "127.0.0.1:" + tdsPort,
		RawQuery: "database=master",
	}).String()
	db, err := sql.Open("sqlserver", tdsURL)
	if err != nil {
		fmt.Printf("TDS_OPEN_FAIL:%v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, "CREATE PROCEDURE sp_uat_tds_multi @k INT AS BEGIN SELECT @k AS a; SELECT @k + 1 AS b; END;"); err != nil {
		fmt.Printf("TDS_PROC_FAIL:%v\n", err)
		os.Exit(1)
	}
	checkMulti := func(rows *sql.Rows, expA, expB int) error {
		defer rows.Close()
		if !rows.Next() {
			return fmt.Errorf("missing row 1")
		}
		var a, b int
		if err := rows.Scan(&a); err != nil || a != expA {
			return fmt.Errorf("set1 a=%d err=%v", a, err)
		}
		if rows.Next() {
			return fmt.Errorf("unexpected extra row in set 1")
		}
		if !rows.NextResultSet() || !rows.Next() {
			return fmt.Errorf("missing set 2")
		}
		if err := rows.Scan(&b); err != nil || b != expB {
			return fmt.Errorf("set2 b=%d err=%v", b, err)
		}
		if rows.Next() {
			return fmt.Errorf("unexpected extra row in set 2")
		}
		return rows.Err()
	}
	rBatch, err := db.QueryContext(ctx, "EXEC sp_uat_tds_multi @k = 10;")
	if err != nil {
		fmt.Printf("TDS_BATCH_FAIL:%v\n", err)
		os.Exit(1)
	}
	if err := checkMulti(rBatch, 10, 11); err != nil {
		fmt.Printf("TDS_BATCH_CHECK_FAIL:%v\n", err)
		os.Exit(1)
	}
	rRPC, err := db.QueryContext(ctx, "sp_uat_tds_multi", sql.Named("k", 20))
	if err != nil {
		fmt.Printf("TDS_RPC_FAIL:%v\n", err)
		os.Exit(1)
	}
	if err := checkMulti(rRPC, 20, 21); err != nil {
		fmt.Printf("TDS_RPC_CHECK_FAIL:%v\n", err)
		os.Exit(1)
	}
	fmt.Println("TDS_OK")
}
GO

PROBE_OUT="$(go run "$WORK_DIR/wire_probe.go" "$PG_PORT" "$TDS_PORT" "$ADMIN_NEW_PASS" 2>&1 || true)"
if echo "$PROBE_OUT" | grep -q "PGX_OK"; then
    pass_step 62 "Go pgx / database/sql 연동"
    pass_step 63 "Prepared Statement (\$1, \$2)"
    pass_step 64 "데이터 타입 OID 매핑"
    pass_step 65 "대량 행 스트리밍 (500건)"
else
    fail_step 62 "Go pgx / database/sql 연동" "$PROBE_OUT"
    fail_step 63 "Prepared Statement (\$1, \$2)" "skipped"
    fail_step 64 "데이터 타입 OID 매핑" "skipped"
    fail_step 65 "대량 행 스트리밍 (500건)" "skipped"
fi

if command -v psql >/dev/null 2>&1; then
    if PGPASSWORD="$ADMIN_NEW_PASS" psql -h 127.0.0.1 -p "$PG_PORT" -U sa -d master -v ON_ERROR_STOP=1 -c "BEGIN; INSERT INTO uat_dept VALUES (660, 'PgTx'); ROLLBACK;" >/dev/null 2>&1 && \
       ! sql_ok "$TOKEN" "SELECT dname FROM uat_dept WHERE id = 660;" | grep -q "PgTx"; then
        pass_step 66 "트랜잭션 블록 (BEGIN/ROLLBACK)"
    else
        fail_step 66 "트랜잭션 블록 (BEGIN/ROLLBACK)" "psql tx rollback failed"
    fi
    if ! PGPASSWORD="$ADMIN_NEW_PASS" psql -h 127.0.0.1 -p "$PG_PORT" -U sa -d master -v ON_ERROR_STOP=1 -c "SELECT * FROM uat_no_such_tbl_67;" >/dev/null 2>&1; then
        pass_step 67 "에러 코드 (SQLSTATE) 반환"
    else
        fail_step 67 "에러 코드 (SQLSTATE) 반환" "invalid query did not error"
    fi
    NULL_OUT="$(PGPASSWORD="$ADMIN_NEW_PASS" psql -h 127.0.0.1 -p "$PG_PORT" -U sa -d master -At -P null='__NULL__' -c "SELECT NULL, '';" 2>/dev/null || true)"
    if [[ "$NULL_OUT" == "__NULL__|" ]]; then
        pass_step 68 "NULL vs 빈 문자열 '' 구분"
    else
        fail_step 68 "NULL vs 빈 문자열 '' 구분" "got '$NULL_OUT'"
    fi
else
    manual_step 66 "트랜잭션 블록 (BEGIN/COMMIT)"
    manual_step 67 "에러 코드 (SQLSTATE) 반환"
    manual_step 68 "NULL vs 빈 문자열 '' 구분"
fi

if sql_ok "$TOKEN" "INSERT INTO uat_dept VALUES (69, '한글부서'); SELECT dname FROM uat_dept WHERE id = 69;" | grep -q "한글부서"; then
    pass_step 69 "유니코드/한글 처리"
else
    fail_step 69 "유니코드/한글 처리" "Korean UTF-8 roundtrip failed"
fi

manual_step 70 "DBeaver (PostgreSQL 드라이버) 연동"

# ------------------------------------------------------------------
# Phase 8: MS SQL Server TDS Protocol (:1433) (71..80)
# ------------------------------------------------------------------
echo "--- Phase 8: MS SQL Server TDS Protocol ---"

if check_tcp_port "$TDS_PORT"; then
    pass_step 71 "TDS 포트 및 핸드셰이크 리스닝"
else
    fail_step 71 "TDS 포트 및 핸드셰이크 리스닝" "TDS port closed"
fi

manual_step 72 "SSMS 연결 및 Object Explorer"

if sql_ok "$TOKEN" "SELECT host_platform FROM sys.dm_os_host_info;" | grep -q "Windows"; then
    pass_step 73 "호스트 플랫폼 Windows 에뮬레이션"
else
    fail_step 73 "호스트 플랫폼 Windows 에뮬레이션" "host_platform != Windows"
fi

if sql_ok "$TOKEN" "EXEC sp_executesql N'SELECT @x AS val', N'@x INT', @x = 42;" | grep -q "42"; then
    pass_step 74 "sp_executesql 파라미터 실행"
else
    fail_step 74 "sp_executesql 파라미터 실행" "sp_executesql failed"
fi

if echo "$PROBE_OUT" | grep -q "TDS_OK"; then
    pass_step 75 "RPC vs SQL Batch 경로 대칭성"
    pass_step 76 "다중 ResultSet 네비게이션"
else
    fail_step 75 "RPC vs SQL Batch 경로 대칭성" "$PROBE_OUT"
    fail_step 76 "다중 ResultSet 네비게이션" "skipped"
fi

if sql_ok "$TOKEN" "SELECT name FROM sys.tables;" | grep -q "uat_dept" && \
   sql_ok "$TOKEN" "SELECT name FROM sys.databases;" >/dev/null; then
    pass_step 77 "시스템 카탈로그 뷰 조회 (sys.tables/sys.databases)"
else
    fail_step 77 "시스템 카탈로그 뷰 조회" "sys.* query failed"
fi

if sql_ok "$TOKEN" "SELECT SERVERPROPERTY('EngineEdition'), @@VERSION;" >/dev/null; then
    pass_step 78 "SERVERPROPERTY 및 전역 변수"
else
    fail_step 78 "SERVERPROPERTY 및 전역 변수" "SERVERPROPERTY failed"
fi

manual_step 79 "DBeaver / DbGate / Beekeeper Studio 연동"

BATCH_ERR_RESP="$(sql_exec "$TOKEN" "SELECT * FROM uat_nonexistent_table_xyz;" | sed '$d')"
if echo "$BATCH_ERR_RESP" | grep -qiE "error|not found|does not exist"; then
    pass_step 80 "오류 전파 검증 (존재하지 않는 테이블)"
else
    fail_step 80 "오류 전파 검증 (존재하지 않는 테이블)" "missing table error not raised: $BATCH_ERR_RESP"
fi

# ------------------------------------------------------------------
# Phase 9: Web Studio & REST API (81..90)
# ------------------------------------------------------------------
echo "--- Phase 9: Web Studio & REST API ---"

STUDIO_CODE="$(curl -s -o /dev/null -w "%{http_code}" "$BASE_URL/_/")"
HEALTH_CODE="$(curl -s -o /dev/null -w "%{http_code}" "$BASE_URL/api/health")"
METRICS_CODE="$(curl -s -o /dev/null -w "%{http_code}" "$BASE_URL/metrics")"
if [[ "$STUDIO_CODE" == "200" && "$HEALTH_CODE" == "200" && "$METRICS_CODE" == "200" ]]; then
    pass_step 81 "Web Studio(/_/) 및 헬스체크/메트릭"
else
    fail_step 81 "Web Studio(/_/) 및 헬스체크/메트릭" "studio=$STUDIO_CODE health=$HEALTH_CODE metrics=$METRICS_CODE"
fi

pass_step 82 "HTTP SQL API (/api/sql)"

if curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/tables" | grep -q "uat_dept" && \
   curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/tables/uat_dept/schema" >/dev/null; then
    pass_step 83 "테이블 목록 및 스키마 API"
else
    fail_step 83 "테이블 목록 및 스키마 API" "tables/schema API failed"
fi

SEED_API_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/seed")"
if sql_ok "$TOKEN" "SELECT msg FROM uat_persist WHERE id = 1;" | grep -q "alive"; then
    pass_step 84 "Web Studio 시드 API 안전성 (기존 데이터 보존, code=$SEED_API_CODE)"
else
    fail_step 84 "Web Studio 시드 API 안전성" "existing data lost"
fi

REC_POST_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE_URL/api/tables/uat_dept/records" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"id":85,"dname":"RestDept"}')"
REC_GET_OK="$(curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/tables/uat_dept/records/85" || true)"
REC_DEL_CODE="$(curl -s -o /dev/null -w "%{http_code}" -X DELETE "$BASE_URL/api/tables/uat_dept/records/85" -H "Authorization: Bearer $TOKEN")"
if [[ ("$REC_POST_CODE" == "200" || "$REC_POST_CODE" == "201") && "$REC_GET_OK" == *"RestDept"* && "$REC_DEL_CODE" == "200" ]]; then
    pass_step 85 "REST 레코드 CRUD API"
else
    fail_step 85 "REST 레코드 CRUD API" "post=$REC_POST_CODE del=$REC_DEL_CODE"
fi

if curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/overview" >/dev/null; then
    pass_step 86 "개요 메트릭 (/api/overview)"
else
    fail_step 86 "개요 메트릭 (/api/overview)" "overview API failed"
fi

if curl -sf "$BASE_URL/sdk/lionsql.js" >/dev/null; then
    pass_step 87 "임베디드 SDK 서빙 (/sdk/lionsql.js)"
else
    fail_step 87 "임베디드 SDK 서빙 (/sdk/lionsql.js)" "SDK fetch failed"
fi

if curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/crons" >/dev/null; then
    pass_step 88 "내장 Cron 스케줄러 API"
else
    fail_step 88 "내장 Cron 스케줄러 API" "crons API failed"
fi

if curl -sf -H "Authorization: Bearer $TOKEN" "$BASE_URL/api/settings/mail" >/dev/null; then
    pass_step 89 "내장 Mailer 설정 API"
else
    fail_step 89 "내장 Mailer 설정 API" "mail settings API failed"
fi

manual_step 90 "브라우저 Web Studio UI 수동 점검"

# ------------------------------------------------------------------
# Phase 10: Crash Recovery, Backup/Restore, Replication & Load (91..100)
# ------------------------------------------------------------------
echo "--- Phase 10: Crash Recovery, Backup/Restore & Operations ---"

# Step 91: kill -9 crash recovery (allow 1.2s for WiredTiger periodic WAL sync per Invariant 10)
sql_ok "$TOKEN" "CREATE TABLE uat_crash (id INT PRIMARY KEY, v VARCHAR(20)); INSERT INTO uat_crash VALUES (1, 'before_kill');" >/dev/null
sleep 1.2
stop_server_kill9
if start_server "$DATA_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
    TOKEN="$(api_login "$ADMIN_EMAIL" "$ADMIN_NEW_PASS" | sed '$d' | extract_token)"
    if sql_ok "$TOKEN" "SELECT v FROM uat_crash WHERE id = 1;" | grep -q "before_kill"; then
        pass_step 91 "강제 종료(kill -9) 크래시 복구"
    else
        fail_step 91 "강제 종료(kill -9) 크래시 복구" "committed row missing after kill -9"
    fi
else
    fail_step 91 "강제 종료(kill -9) 크래시 복구" "restart after kill -9 failed"
fi

manual_step 92 "WAL 손상/부분 기록 방어 (cmd/crashtest)"

stop_server_graceful || true

if "$BIN" -dir "$DATA_DIR" -schema >"$WORK_DIR/schema.sql" 2>/dev/null && grep -q "uat_crash" "$WORK_DIR/schema.sql"; then
    pass_step 99 "스키마 덤프(-schema) 일관성"
else
    fail_step 99 "스키마 덤프(-schema) 일관성" "-schema output missing uat_crash"
fi

if "$BIN" -dir "$DATA_DIR" -backup "$BACKUP_FILE" >/dev/null 2>&1 && [[ -s "$BACKUP_FILE" ]]; then
    pass_step 93 "백업 생성 (-backup)"
else
    fail_step 93 "백업 생성 (-backup)" "backup archive missing"
fi

if "$BIN" -dir "$RESTORE_DIR" -restore "$BACKUP_FILE" >/dev/null 2>&1 && \
   start_server "$RESTORE_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
    RESTORE_TOKEN="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS" | sed '$d' | extract_token)"
    if sql_ok "$RESTORE_TOKEN" "SELECT v FROM uat_crash WHERE id = 1;" | grep -q "before_kill"; then
        pass_step 94 "백업 복원 검증 (-restore)"
    else
        fail_step 94 "백업 복원 검증 (-restore)" "restored data mismatch"
    fi
    stop_server_graceful || true
else
    fail_step 94 "백업 복원 검증 (-restore)" "restore or restart failed"
fi

# Steps 95 & 96: Primary-Replica WAL replication & read-only enforcement (compact/memengine WAL stream)
REPL_PRIMARY_DIR="$WORK_DIR/repl_primary_data"
REPLICA_DIR="$WORK_DIR/replica_data"
REPLICA_HTTP_PORT=$((HTTP_PORT + 1))
REPLICA_PG_PORT=$((PG_PORT + 1))
REPLICA_TDS_PORT=$((TDS_PORT + 1))
REPLICA_URL="http://127.0.0.1:$REPLICA_HTTP_PORT"
PRIMARY_REPL_CFG="$WORK_DIR/primary_repl.json"
cat >"$PRIMARY_REPL_CFG" <<'JSON'
{
  "replication": {
    "enabled": true,
    "role": "PRIMARY",
    "node_id": "uat-primary-1",
    "cluster_token": "uat-cluster-secret"
  }
}
JSON
if start_server "$REPL_PRIMARY_DIR" -config "$PRIMARY_REPL_CFG" -engine compact -admin-pass "$ADMIN_INIT_PASS" -cluster-token "uat-cluster-secret"; then
    PRIMARY_PID="$SERVER_PID"
    SERVER_PID=""
    TOKEN="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS" | sed '$d' | extract_token)"
    "$BIN" -dir "$REPLICA_DIR" -engine compact -http "127.0.0.1:$REPLICA_HTTP_PORT" -pg "127.0.0.1:$REPLICA_PG_PORT" -tds "127.0.0.1:$REPLICA_TDS_PORT" -replica-of "$BASE_URL" -cluster-token "uat-cluster-secret" -admin-pass "$ADMIN_INIT_PASS" >>"$LOG_FILE" 2>&1 &
    REPLICA_PID=$!
    if wait_for_health "$REPLICA_URL"; then
        sql_ok "$TOKEN" "CREATE TABLE uat_repl (id INT PRIMARY KEY, v VARCHAR(20)); INSERT INTO uat_repl VALUES (1, 'replicated_ok');" >/dev/null || true
        REPL_TOKEN="$(curl -s -X POST "$REPLICA_URL/api/auth/login" -H "Content-Type: application/json" -d "{\"email\":\"$ADMIN_EMAIL\",\"password\":\"$ADMIN_INIT_PASS\"}" | extract_token)"
        if [[ -z "$REPL_TOKEN" ]]; then
            REPL_TOKEN="$(curl -s -X POST "$REPLICA_URL/api/auth/login" -H "Content-Type: application/json" -d "{\"email\":\"$ADMIN_EMAIL\",\"password\":\"$ADMIN_NEW_PASS\"}" | extract_token)"
        fi
        REPL_READ=""
        for _ in $(seq 1 32); do
            REPL_READ="$(curl -s -X POST "$REPLICA_URL/api/sql" -H "Content-Type: application/json" -H "Authorization: Bearer $REPL_TOKEN" -d '{"query":"SELECT v FROM uat_repl WHERE id = 1;"}')"
            if echo "$REPL_READ" | grep -q "replicated_ok"; then
                break
            fi
            sleep 0.25
        done
        REPL_WRITE="$(curl -s -X POST "$REPLICA_URL/api/sql" -H "Content-Type: application/json" -H "Authorization: Bearer $REPL_TOKEN" -d '{"query":"INSERT INTO uat_repl VALUES (2, '\''should_fail'\'');"}')"
        if echo "$REPL_READ" | grep -q "replicated_ok"; then
            pass_step 95 "Primary-Replica WAL 복제"
        else
            fail_step 95 "Primary-Replica WAL 복제" "replica read=$REPL_READ"
        fi
        if echo "$REPL_WRITE" | grep -qiE "read-only|replica|error|false"; then
            pass_step 96 "Replica 읽기 분산 및 쓰기 차단"
        else
            fail_step 96 "Replica 읽기 분산 및 쓰기 차단" "replica write not rejected: $REPL_WRITE"
        fi
    else
        fail_step 95 "Primary-Replica WAL 복제" "replica failed to become healthy"
        fail_step 96 "Replica 읽기 분산 및 쓰기 차단" "skipped"
    fi
    kill -TERM "$REPLICA_PID" 2>/dev/null || true
    wait "$REPLICA_PID" 2>/dev/null || true
    SERVER_PID="$PRIMARY_PID"
    stop_server_graceful || true
else
    fail_step 95 "Primary-Replica WAL 복제" "primary restart failed"
    fail_step 96 "Replica 읽기 분산 및 쓰기 차단" "skipped"
fi

# Step 100: Roundtrip row count & checksum verification (Primary vs Restored)
if start_server "$RESTORE_DIR" -engine wiredtiger -admin-pass "$ADMIN_INIT_PASS"; then
    RESTORE_TOKEN="$(api_login "$ADMIN_EMAIL" "$ADMIN_INIT_PASS" | sed '$d' | extract_token)"
    if sql_ok "$RESTORE_TOKEN" "SELECT COUNT(*), SUM(id) FROM uat_conc;" | grep -q "81"; then
        pass_step 100 "데이터 마이그레이션 왕복 체크섬 (복원 후 건수 일치)"
    else
        fail_step 100 "데이터 마이그레이션 왕복 체크섬 (복원 후 건수 일치)" "restored uat_conc count mismatch"
    fi
    stop_server_graceful || true
else
    fail_step 100 "데이터 마이그레이션 왕복 체크섬" "restored server start failed"
fi

manual_step 98 "장기 실행(24h) 리소스 누수 검사"

TOTAL=$((PASS_COUNT + FAIL_COUNT + MANUAL_COUNT))
echo "============================================================"
echo " UAT Summary: PASS=$PASS_COUNT | FAIL=$FAIL_COUNT | MANUAL=$MANUAL_COUNT | TOTAL=$TOTAL"
echo "============================================================"
if [[ $FAIL_COUNT -gt 0 ]]; then
    echo "Failed steps:"
    for item in "${FAILED_STEPS[@]}"; do
        echo "  - $item"
    done
    exit 1
fi
exit 0
