# LionSQL v0.99.2 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.99.2.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.99.2.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.2.ko.md))

> - **Release Date**: 2026-12-30
> - **Release Version**: `v0.99.2` (Stabilization & Security Patch Release)
> - **Breaking Changes**: None (legacy `salt:sha256` password hashes auto-upgrade on login)

---

## 1. Summary

LionSQL `v0.99.2` is a stabilization release consolidating 32 commits since `v0.99.1`, including adversarial review fixes, stdlib PBKDF2 password hashing, real-world open-source application fixes, and the new parallel Gate 7 integration verifier:

1. **Adversarial Review Hardening (`83d2ef69`, `6be70c35`, `720638f4`, `0d0223ee`, `b87e21ed`, `c7f2a541`)**
   - Resolved 9 critical findings and Wave 2-4 high/medium defects across storage, transactions, SQL pipeline, engine, auth, webhook masking, TLS, API, and backup.
   - Guarded `Database`/`SkipRowMaps` under `stateMu`, checked `DROP CASCADE` targets before removing child FKs, bounded drop-column snapshots, and fixed trigger transient table forwarding (`inserted`/`deleted`).

2. **Stdlib PBKDF2-HMAC-SHA-256 Password Hashing (`1bf66ab5`, `c879eb5b`)**
   - Replaced legacy `salt:sha256` hashing with Go stdlib `crypto/pbkdf2` (`$pbkdf2-sha256$i=4096$<salt>$<key>`), zero external crypto dependency.
   - Moved password verification outside `AuthService.mu.RLock()` and preserved transparent automatic upgrade on login for both SQL users and built-in admin accounts (`sa`/`postgres`/`admin`).

3. **Real-World App & ORM Compatibility Fixes (`3417cb57`, `26b48076`, `e00f68ce`, `e958d9b8`, `d570675e`)**
   - **Redmine (WiredTiger)**: Fixed pure `RENAME COLUMN` silently wiping existing values to `NULL` by skipping re-encoding on name-only changes and copying by ordinal when equal-length re-encoding is needed.
   - **Grafana**: Fixed composite index fallback seeking non-leading column (`Columns[1]`), preserved `BIGINT`/`SMALLINT`/`TINYINT` precision in `CastExpr.String()`, and preserved quoted reserved keywords (e.g., `"group"`) in projection aliases.
   - **Metabase v64**: Registered `pg_get_serial_sequence` as a real `pkg/proc` system builtin.
   - **TypeORM / Prisma**: Stripped qualifiers in point-lookup projections, returned PostgreSQL version string for `pg_catalog.version()`, and inferred `_text` OID for `ANY($1)`.

4. **Parallel 17-App Gate 7 Verifier (`4460afee`)**
   - Added `scripts/verify_apps_gate7.py` running 17 unmodified open-source apps across 2 load-balanced lanes in ~2.5 minutes.

---

## 2. Verification Results

- **Gate 1-6**: Binder/Auth/Security/E2E, `verify_report.sh` (13/13 domains), `sqllogictest` (90/90 files, 380,184 queries, 0 mismatches), `test/slt_proc` (834/1,304), `kill -9` crash recovery, `soaktest`, `tpcc-runtime`, and live differential fuzzing (PG16 100.00% / SQL Server 99.84%, 0 value mismatches).
- **Gate 7 (`scripts/verify_apps_gate7.py`, `4460afee`)**: `17/17 PASS` in `153.4s` (Grafana, Metabase, Redmine, Gitea, Plane, Directus, GoCD, Woodpecker, Vaultwarden, Casdoor, n8n, Outline, Wiki.js, Umami, Vikunja, Docmost, DuckDB).
- **Upgrade Smoke**: Verified `v0.99.1` WiredTiger/WAL data directory and legacy `salt:sha256` `auth.json` open cleanly on `v0.99.2` with data preserved and password hashes auto-upgraded on login.
