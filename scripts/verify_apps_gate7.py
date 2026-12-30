#!/usr/bin/env python3
"""
LionSQL Gate 7: Parallel Real-World Application Integration Suite (17 apps).

Runs two load-balanced lanes in parallel with isolated ports, temp data dirs,
and container names so the full 17-app sweep completes in ~2 minutes when
Docker images are cached locally.

Usage:
  python3 scripts/verify_apps_gate7.py
  python3 scripts/verify_apps_gate7.py --only=grafana,redmine,metabase
  python3 scripts/verify_apps_gate7.py --sequential
"""

import argparse
import concurrent.futures
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Callable, List, Optional, Tuple

REPO_ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
LIONSQL_BIN = os.path.join(REPO_ROOT, "bin", "lionsql")
DEFAULT_PASS = "TestPass2026!"
GRAFANA_DIR = os.environ.get("GRAFANA_DIR", "/Users/maro/Projects/grafana")

print_lock = threading.Lock()


def log(msg: str) -> None:
    with print_lock:
        print(msg, flush=True)


def http_status(url: str, timeout: float = 2.0) -> Optional[int]:
    try:
        with urllib.request.urlopen(url, timeout=timeout) as resp:
            return resp.status
    except urllib.error.HTTPError as e:
        return e.code if e.code < 500 else None
    except Exception:
        return None


def wait_for_lionsql(http_port: int, proc: subprocess.Popen, timeout: float = 15.0) -> bool:
    deadline = time.time() + timeout
    url = f"http://127.0.0.1:{http_port}/api/health"
    while time.time() < deadline:
        if proc.poll() is not None:
            return False
        if http_status(url) == 200:
            return True
        time.sleep(0.25)
    return False


def stop_proc(proc: Optional[subprocess.Popen]) -> None:
    if proc is None:
        return
    try:
        proc.send_signal(signal.SIGTERM)
        proc.wait(timeout=8)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)
    except Exception:
        pass


@dataclass
class AppSpec:
    name: str
    lane: int  # 0 (Lane A) or 1 (Lane B)
    timeout: int = 90
    dialect: Optional[str] = None
    health_path: Optional[str] = None
    wait_exit: bool = False
    error_keywords: Tuple[str, ...] = ("error", "pq:", "fatal", "panic")
    ignore_error_substrings: Tuple[str, ...] = ()
    docker_image: Optional[str] = None
    container_port: int = 0
    host_port: int = 0
    env_fn: Optional[Callable[[int, int, str], List[str]]] = None
    cmd_args: List[str] = field(default_factory=list)
    custom_runner: Optional[Callable[["AppSpec", int, int, int], Tuple[bool, float, str]]] = None


def run_grafana(spec: AppSpec, pg_port: int, tds_port: int, http_port: int) -> Tuple[bool, float, str]:
    graf_bin = os.path.join(GRAFANA_DIR, "bin", "grafana")
    if not os.path.exists(graf_bin):
        return False, 0.0, f"grafana binary not found at {graf_bin}"

    data_dir = tempfile.mkdtemp(prefix="lionsql_g7_grafana_")
    graf_data = tempfile.mkdtemp(prefix="lionsql_g7_grafdata_")
    graf_http = 13100 if spec.lane == 0 else 23100
    ini_path = os.path.join(graf_data, "custom.ini")
    log_path = os.path.join(graf_data, "grafana.log")
    with open(ini_path, "w") as f:
        f.write(f"""app_mode = production
[server]
http_port = {graf_http}
domain = localhost
root_url = http://localhost:{graf_http}/

[database]
type = postgres
host = 127.0.0.1:{pg_port}
name = grafana
user = admin
password = {DEFAULT_PASS}
ssl_mode = disable
max_idle_conn = 16
max_open_conn = 32
conn_max_lifetime = 14400

[security]
admin_user = admin
admin_password = {DEFAULT_PASS}
cookie_secure = false

[paths]
data = {graf_data}/data
logs = {graf_data}/log
plugins = {GRAFANA_DIR}/data/plugins
provisioning = {GRAFANA_DIR}/conf/provisioning

[analytics]
reporting_enabled = false
check_for_updates = false

[plugins]
check_for_updates = false

[log]
mode = console
level = info
""")

    srv = subprocess.Popen(
        [LIONSQL_BIN, "serve", "-dir", data_dir, "-engine", "wiredtiger",
         "-pg", f"127.0.0.1:{pg_port}", "-tds", f"127.0.0.1:{tds_port}",
         "-http", f"127.0.0.1:{http_port}", "-admin-pass", DEFAULT_PASS],
        stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT,
    )
    graf = None
    start = time.time()
    try:
        if not wait_for_lionsql(http_port, srv):
            return False, time.time() - start, "LionSQL failed to start"
        with open(log_path, "w") as glog:
            graf = subprocess.Popen(
                [graf_bin, "server", "--config", ini_path],
                cwd=GRAFANA_DIR, stdout=glog, stderr=subprocess.STDOUT,
            )
            status = None
            while time.time() - start < spec.timeout:
                if graf.poll() is not None:
                    break
                code = http_status(f"http://127.0.0.1:{graf_http}/api/health")
                if code == 200:
                    status = code
                    break
                time.sleep(0.5)
            time.sleep(1.5)
        with open(log_path) as f:
            lines = f.read().splitlines()
        rv_errs = [l for l in lines if "fetching RV" in l or "error increasing RV" in l or "maxkv" in l]
        elapsed = time.time() - start
        if status == 200 and not rv_errs:
            return True, elapsed, "HTTP 200, rv/maxkv errors=0"
        if status != 200:
            tail = " | ".join(lines[-3:])[:220]
            return False, elapsed, f"no HTTP 200 ({tail})"
        return False, elapsed, f"rv/maxkv errors={len(rv_errs)}: {rv_errs[0][:160]}"
    finally:
        stop_proc(graf)
        stop_proc(srv)
        shutil.rmtree(data_dir, ignore_errors=True)
        shutil.rmtree(graf_data, ignore_errors=True)


def run_duckdb(spec: AppSpec, pg_port: int, tds_port: int, http_port: int) -> Tuple[bool, float, str]:
    start = time.time()
    env = os.environ.copy()
    env["RUN_DUCKDB_E2E"] = "1"
    r = subprocess.run(
        ["go", "test", "-count=1", "-run", "TestE2E_DuckDB_ArrowHTAP_100K", "./test/e2e"],
        cwd=REPO_ROOT, env=env, capture_output=True, text=True,
    )
    elapsed = time.time() - start
    if r.returncode == 0:
        return True, elapsed, "100K Arrow HTAP OK"
    return False, elapsed, (r.stdout + r.stderr).strip().splitlines()[-1][:200]


def run_docker_app(spec: AppSpec, pg_port: int, tds_port: int, http_port: int) -> Tuple[bool, float, str]:
    data_dir = tempfile.mkdtemp(prefix=f"lionsql_g7_{spec.name}_")
    cname = f"lionsql-gate7-{spec.name}"
    subprocess.run(["docker", "rm", "-f", cname], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    lion_cmd = [
        LIONSQL_BIN, "serve", "-dir", data_dir, "-engine", "wiredtiger",
        "-pg", f"0.0.0.0:{pg_port}", "-tds", f"0.0.0.0:{tds_port}",
        "-http", f"127.0.0.1:{http_port}", "-admin-pass", DEFAULT_PASS,
    ]
    if spec.dialect:
        lion_cmd += ["-dialect", spec.dialect]

    srv = subprocess.Popen(lion_cmd, stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
    start = time.time()
    try:
        if not wait_for_lionsql(http_port, srv):
            return False, time.time() - start, "LionSQL failed to start"

        docker_cmd = ["docker", "run", "-d", "--name", cname]
        if spec.host_port and spec.container_port:
            docker_cmd += ["-p", f"{spec.host_port}:{spec.container_port}"]
        if spec.env_fn:
            for e in spec.env_fn(pg_port, tds_port, DEFAULT_PASS):
                docker_cmd += ["-e", e]
        docker_cmd.append(spec.docker_image)
        docker_cmd.extend(spec.cmd_args)

        r = subprocess.run(docker_cmd, capture_output=True, text=True)
        if r.returncode != 0:
            return False, time.time() - start, f"docker run failed: {r.stderr.strip()[:180]}"

        health_url = f"http://127.0.0.1:{spec.host_port}{spec.health_path}" if spec.health_path else None
        status = None
        exit_code = None
        while time.time() - start < spec.timeout:
            if health_url:
                code = http_status(health_url)
                if code is not None:
                    status = code
                    break
            ins = subprocess.run(
                ["docker", "inspect", "-f", "{{.State.Running}}:{{.State.ExitCode}}", cname],
                capture_output=True, text=True,
            )
            parts = ins.stdout.strip().split(":")
            if len(parts) == 2 and parts[0] != "true":
                exit_code = int(parts[1])
                break
            time.sleep(0.75)

        logs = subprocess.run(["docker", "logs", cname], capture_output=True, text=True)
        combined = (logs.stdout + "\n" + logs.stderr).strip()
        errs = [
            l for l in combined.splitlines()
            if any(k in l.lower() for k in spec.error_keywords)
            and not any(ig in l.lower() for ig in spec.ignore_error_substrings)
        ]
        elapsed = time.time() - start
        if (health_url and status is not None) or (spec.wait_exit and exit_code == 0):
            tag = f"HTTP {status}" if status is not None else "EXIT 0"
            note = f"{tag}, err_lines={len(errs)}"
            if errs:
                note += f" ({errs[0][:120]})"
            return True, elapsed, note
        # Failed
        detail = ""
        for l in combined.splitlines():
            if any(k in l.lower() for k in ("psqlexception", "pg::", "aborted", "fatal", "error:")):
                detail = l.strip()[:180]
                break
        if not detail and combined:
            detail = combined.splitlines()[-1][:180]
        return False, elapsed, f"exit={exit_code} {detail}"
    finally:
        subprocess.run(["docker", "rm", "-f", cname], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        stop_proc(srv)
        shutil.rmtree(data_dir, ignore_errors=True)


# Load-balanced 2 parallel lanes (~2 minutes total when images are cached locally)
#   Lane A (~130s): plane, gocd, grafana, directus, gitea, docmost, casdoor, woodpecker
#   Lane B (~109s): metabase, redmine, umami, outline, duckdb, n8n, wikijs, vikunja, vaultwarden
APPS: List[AppSpec] = [
    # --- Lane A ---
    AppSpec(
        name="plane", lane=0, timeout=120, dialect="postgres", wait_exit=True,
        docker_image="makeplane/plane-backend:latest",
        ignore_error_substrings=("add_error_messages",),
        env_fn=lambda pg, tds, pw: [
            f"DATABASE_URL=postgres://admin:{pw}@host.docker.internal:{pg}/lionsql",
            "REDIS_URL=redis://host.docker.internal:6379",
            "SECRET_KEY=smoke-plane-secret-key-1234567890",
            "DEBUG=0",
        ],
        cmd_args=["python", "manage.py", "migrate", "--noinput"],
    ),
    AppSpec(
        name="gocd", lane=0, timeout=120,
        docker_image="gocd/gocd-server:v24.1.0",
        container_port=8153, host_port=18153, health_path="/go/api/v1/health",
        ignore_error_substrings=("ldapplugin", "errorpagemapper", "not all plugins"),
        env_fn=lambda pg, tds, pw: [
            "DB_TYPE=postgresql",
            "DB_HOST=host.docker.internal",
            f"DB_PORT={pg}",
            "DB_NAME=gocd",
            "DB_USER=postgres",
            f"DB_PASSWORD={pw}",
        ],
    ),
    AppSpec(name="grafana", lane=0, timeout=60, custom_runner=run_grafana),
    AppSpec(
        name="directus", lane=0, timeout=75,
        docker_image="directus/directus:latest",
        container_port=8055, host_port=18055, health_path="/server/health",
        env_fn=lambda pg, tds, pw: [
            "KEY=smoke-key-1234567890",
            "SECRET=smoke-secret-1234567890",
            "ADMIN_EMAIL=admin@example.com",
            "ADMIN_PASSWORD=AdminPass123!",
            "DB_CLIENT=pg",
            "DB_HOST=host.docker.internal",
            f"DB_PORT={pg}",
            "DB_DATABASE=master",
            "DB_USER=postgres",
            f"DB_PASSWORD={pw}",
        ],
    ),
    AppSpec(
        name="gitea", lane=0, timeout=60,
        docker_image="gitea/gitea:1.22",
        container_port=3000, host_port=13000, health_path="/api/v1/version",
        env_fn=lambda pg, tds, pw: [
            "GITEA__database__DB_TYPE=postgres",
            f"GITEA__database__HOST=host.docker.internal:{pg}",
            "GITEA__database__NAME=gitea",
            "GITEA__database__USER=postgres",
            f"GITEA__database__PASSWD={pw}",
            "GITEA__database__SSL_MODE=disable",
            "GITEA__security__INSTALL_LOCK=true",
            "GITEA__server__ROOT_URL=http://localhost:13000/",
        ],
    ),
    AppSpec(
        name="docmost", lane=0, timeout=75, dialect="postgres",
        docker_image="docmost/docmost:latest",
        container_port=3000, host_port=13005, health_path="/api/health",
        ignore_error_substrings=("verification-reconcile", "page_verifications"),
        env_fn=lambda pg, tds, pw: [
            "APP_URL=http://localhost:13005",
            "APP_SECRET=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
            f"DATABASE_URL=postgres://admin:{pw}@host.docker.internal:{pg}/lionsql",
            "REDIS_URL=redis://host.docker.internal:6379/3",
            "STORAGE_DRIVER=local",
        ],
    ),
    AppSpec(
        name="casdoor", lane=0, timeout=60,
        docker_image="casbin/casdoor:latest",
        container_port=8000, host_port=18000, health_path="/",
        env_fn=lambda pg, tds, pw: [
            "driverName=postgres",
            f"dataSourceName=user=postgres password={pw} host=host.docker.internal port={pg} sslmode=disable dbname=casdoor",
            "dbName=casdoor",
            "showSql=false",
        ],
    ),
    AppSpec(
        name="woodpecker", lane=0, timeout=45,
        docker_image="woodpeckerci/woodpecker-server:v3",
        container_port=8000, host_port=18001, health_path="/healthz",
        env_fn=lambda pg, tds, pw: [
            "WOODPECKER_OPEN=true",
            "WOODPECKER_HOST=http://localhost:18001",
            "WOODPECKER_AGENT_SECRET=smoke-secret-1234567890123456",
            "WOODPECKER_ADMIN=admin",
            "WOODPECKER_GITEA=true",
            "WOODPECKER_GITEA_URL=http://localhost:3000",
            "WOODPECKER_GITEA_CLIENT=dummy",
            "WOODPECKER_GITEA_SECRET=dummy",
            "WOODPECKER_DATABASE_DRIVER=postgres",
            f"WOODPECKER_DATABASE_DATASOURCE=postgres://postgres:{pw}@host.docker.internal:{pg}/woodpecker?sslmode=disable",
        ],
    ),

    # --- Lane B ---
    AppSpec(
        name="metabase", lane=1, timeout=120,
        docker_image="metabase/metabase:latest",
        container_port=3000, host_port=23004, health_path="/api/health",
        error_keywords=("psqlexception", "migrationfailed", "fatal"),
        env_fn=lambda pg, tds, pw: [
            "MB_DB_TYPE=postgres",
            "MB_DB_DBNAME=metabase",
            f"MB_DB_PORT={pg}",
            "MB_DB_USER=postgres",
            f"MB_DB_PASS={pw}",
            "MB_DB_HOST=host.docker.internal",
        ],
    ),
    AppSpec(
        name="redmine", lane=1, timeout=90,
        docker_image="redmine:latest",
        container_port=3000, host_port=23001, health_path="/",
        error_keywords=("pg::", "aborted", "fatal"),
        env_fn=lambda pg, tds, pw: [
            "REDMINE_DB_POSTGRES=host.docker.internal",
            f"REDMINE_DB_PORT={pg}",
            "REDMINE_DB_DATABASE=redmine",
            "REDMINE_DB_USERNAME=postgres",
            f"REDMINE_DB_PASSWORD={pw}",
            "REDMINE_SECRET_KEY_BASE=smoke-secret-key-base-1234567890abcdef",
        ],
    ),
    AppSpec(
        name="umami", lane=1, timeout=60, dialect="postgres",
        docker_image="ghcr.io/umami-software/umami:postgresql-latest",
        container_port=3000, host_port=23003, health_path="/api/heartbeat",
        env_fn=lambda pg, tds, pw: [
            f"DATABASE_URL=postgresql://admin:{pw}@host.docker.internal:{pg}/lionsql?sslmode=disable",
            "APP_SECRET=lionsql-umami-secret-key-32chars-min!",
        ],
    ),
    AppSpec(
        name="outline", lane=1, timeout=75, dialect="postgres",
        docker_image="outlinewiki/outline:latest",
        container_port=3001, host_port=23002, health_path="/_health",
        env_fn=lambda pg, tds, pw: [
            f"DATABASE_URL=postgres://admin:{pw}@host.docker.internal:{pg}/lionsql",
            "PGSSLMODE=disable",
            "FORCE_HTTPS=false",
            "REDIS_URL=redis://host.docker.internal:6379/1",
            "SECRET_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
            "UTILS_SECRET=abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567",
            "URL=http://localhost:23002",
            "PORT=3001",
            "NODE_ENV=production",
            "FILE_STORAGE=local",
            "FILE_STORAGE_LOCAL_ROOT_DIR=/tmp/outline-data",
        ],
    ),
    AppSpec(name="duckdb", lane=1, timeout=120, custom_runner=run_duckdb),
    AppSpec(
        name="n8n", lane=1, timeout=75, dialect="postgres",
        docker_image="docker.n8n.io/n8nio/n8n:latest",
        container_port=5678, host_port=25678, health_path="/healthz",
        env_fn=lambda pg, tds, pw: [
            "DB_TYPE=postgresdb",
            "DB_POSTGRESDB_HOST=host.docker.internal",
            f"DB_POSTGRESDB_PORT={pg}",
            "DB_POSTGRESDB_DATABASE=lionsql",
            "DB_POSTGRESDB_USER=admin",
            f"DB_POSTGRESDB_PASSWORD={pw}",
            "N8N_SECURE_COOKIE=false",
            "GENERIC_TIMEZONE=Asia/Seoul",
        ],
    ),
    AppSpec(
        name="wikijs", lane=1, timeout=60,
        docker_image="ghcr.io/requarks/wiki:2",
        container_port=3000, host_port=23005, health_path="/healthz",
        env_fn=lambda pg, tds, pw: [
            "DB_TYPE=postgres",
            "DB_HOST=host.docker.internal",
            f"DB_PORT={pg}",
            "DB_NAME=wikijs",
            "DB_USER=postgres",
            f"DB_PASS={pw}",
        ],
    ),
    AppSpec(
        name="vikunja", lane=1, timeout=45,
        docker_image="vikunja/vikunja:latest",
        container_port=3456, host_port=23456, health_path="/api/v1/info",
        env_fn=lambda pg, tds, pw: [
            "VIKUNJA_DATABASE_TYPE=postgres",
            f"VIKUNJA_DATABASE_HOST=host.docker.internal:{pg}",
            "VIKUNJA_DATABASE_USER=postgres",
            f"VIKUNJA_DATABASE_PASSWORD={pw}",
            "VIKUNJA_DATABASE_DATABASE=vikunja",
            "VIKUNJA_DATABASE_SSLMODE=disable",
            "VIKUNJA_SERVICE_SECRET=lion-sql-vikunja-secret-jwt-key-32bytes",
            "VIKUNJA_SERVICE_PUBLICURL=http://localhost:23456",
            "VIKUNJA_FILES_BASEPATH=/tmp/vikunja-files",
        ],
    ),
    AppSpec(
        name="vaultwarden", lane=1, timeout=45,
        docker_image="vaultwarden/server:latest",
        container_port=80, host_port=28002, health_path="/alive",
        env_fn=lambda pg, tds, pw: [
            f"DATABASE_URL=postgresql://admin:{pw}@host.docker.internal:{pg}/vaultwarden",
            "ROCKET_ADDRESS=0.0.0.0",
            "I_REALLY_WANT_VOLATILE_STORAGE=true",
        ],
    ),
]


def lane_ports(lane: int) -> Tuple[int, int, int]:
    if lane == 0:
        return 15433, 11433, 18091
    return 25433, 21433, 28091


def run_lane(lane: int, specs: List[AppSpec]) -> List[Tuple[str, bool, float, str]]:
    pg_port, tds_port, http_port = lane_ports(lane)
    label = "A" if lane == 0 else "B"
    results = []
    for spec in specs:
        log(f"[Lane {label}] START {spec.name}...")
        runner = spec.custom_runner or run_docker_app
        ok, elapsed, note = runner(spec, pg_port, tds_port, http_port)
        verdict = "PASS" if ok else "FAIL"
        log(f"[Lane {label}] {verdict} {spec.name} ({elapsed:.1f}s) - {note}")
        results.append((spec.name, ok, elapsed, note))
    return results


def main() -> int:
    parser = argparse.ArgumentParser(description="LionSQL Gate 7: Parallel 17-App Integration Suite")
    parser.add_argument("--only", default="", help="Comma-separated subset of app names")
    parser.add_argument("--sequential", action="store_true", help="Run all apps sequentially in one lane")
    args = parser.parse_args()

    if not os.path.exists(LIONSQL_BIN):
        print(f"ERROR: LionSQL binary not found at {LIONSQL_BIN}. Build with -tags wiredtiger first.", file=sys.stderr)
        return 1

    selected = APPS
    if args.only.strip():
        wanted = {x.strip().lower() for x in args.only.split(",") if x.strip()}
        selected = [a for a in APPS if a.name.lower() in wanted]
        if not selected:
            print(f"ERROR: no apps matched --only={args.only}", file=sys.stderr)
            return 1

    print("=" * 78)
    print(f"  LionSQL Gate 7: Real-World App Suite ({len(selected)} apps, {'sequential' if args.sequential else '2 parallel lanes'})")
    print("=" * 78)
    wall_start = time.time()

    all_results: List[Tuple[str, bool, float, str]] = []
    if args.sequential:
        all_results = run_lane(0, selected)
    else:
        lane_a = [a for a in selected if a.lane == 0]
        lane_b = [a for a in selected if a.lane == 1]
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            futs = []
            if lane_a:
                futs.append(pool.submit(run_lane, 0, lane_a))
            if lane_b:
                futs.append(pool.submit(run_lane, 1, lane_b))
            for fut in concurrent.futures.as_completed(futs):
                all_results.extend(fut.result())

    wall_elapsed = time.time() - wall_start
    all_results.sort(key=lambda r: r[0])
    passed = sum(1 for _, ok, _, _ in all_results if ok)
    failed = len(all_results) - passed

    print("\n" + "=" * 78)
    print(f"  Gate 7 Summary: {passed}/{len(all_results)} PASS, {failed} FAIL (wall time: {wall_elapsed:.1f}s)")
    print("=" * 78)
    for name, ok, elapsed, note in all_results:
        print(f"  [{'PASS' if ok else 'FAIL'}] {name:<13} {elapsed:5.1f}s  {note}")
    print("=" * 78)
    return 0 if failed == 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
