# LionSQL v0.99.2 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.99.2.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.99.2.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.2.md))

> - **릴리즈 일자**: 2026-12-30
> - **릴리즈 버전**: `v0.99.2` (안정화 및 보안 패치 릴리즈)
> - **호환성 변경(Breaking Changes)**: 없음 (기존 `salt:sha256` 해시는 로그인 시 자동 업그레이드)

---

## 1. 요약

LionSQL `v0.99.2`는 `v0.99.1` 이후 누적된 32개 커밋(적대적 리뷰 수정, 표준 라이브러리 PBKDF2 전환, 실사용 오픈소스 앱 버그 수정, 병렬 Gate 7 검증기 추가)을 반영한 안정화 릴리즈입니다.

1. **적대적 리뷰 수정 (`83d2ef69`, `6be70c35`, `720638f4`, `0d0223ee`, `b87e21ed`, `c7f2a541`)**
   - 스토리지, 트랜잭션, SQL 파이프라인, 엔진, 인증, 웹훅 마스킹, TLS, API, 백업 전반의 Critical 9건 및 Wave 2~4 High/Medium 결함 수정.
   - `stateMu` 하 `Database`/`SkipRowMaps` 보호, `DROP CASCADE` 대상 존재 여부 선제 검증, `DROP COLUMN` 스냅샷 메모리 상한, 트리거 `inserted`/`deleted` 전달 수정.

2. **표준 라이브러리 PBKDF2-HMAC-SHA-256 비밀번호 해시 전환 (`1bf66ab5`, `c879eb5b`)**
   - 기존 `salt:sha256` 해시를 Go 표준 라이브러리 `crypto/pbkdf2`(`$pbkdf2-sha256$i=4096$<salt>$<key>`)로 전환.
   - 비밀번호 검증을 `AuthService.mu.RLock()` 외부로 이동하고, 일반 SQL 계정 및 내장 관리자 계정(`sa`/`postgres`/`admin`) 모두 로그인 시 자동 업그레이드 지원.

3. **실사용 앱 및 ORM 호환성 수정 (`3417cb57`, `26b48076`, `e00f68ce`, `e958d9b8`, `d570675e`)**
   - **Redmine (WiredTiger)**: 단순 `RENAME COLUMN` 시 기존 값이 `NULL`로 덮어쓰여지던 버그 수정.
   - **Grafana**: 복합 인덱스 선행 컬럼 외(`Columns[1]`) seek 버그, `CastExpr.String()`의 `BIGINT`/`SMALLINT`/`TINYINT` 정밀도 유실, 따옴표로 감싼 예약어 컬럼명(`"group"`) 별칭 유실 수정.
   - **Metabase v64**: `pg_get_serial_sequence`를 `pkg/proc` 시스템 내장 함수로 정식 등록.
   - **TypeORM / Prisma**: point-lookup projection 한정자 제거, `pg_catalog.version()` PostgreSQL 버전 문자열 반환, `ANY($1)` `_text` OID 추론 수정.

4. **17개 앱 병렬 Gate 7 검증기 추가 (`4460afee`)**
   - `scripts/verify_apps_gate7.py`를 통해 수정되지 않은 오픈소스 앱 17종을 2개 병렬 레인(~2분 30초)으로 자동 검증.

---

## 2. 검증 결과

- **Gate 1~6**: Binder/Auth/Security/E2E, `verify_report.sh`(13/13 도메인), `sqllogictest`(90/90 파일, 380,184 쿼리, 0 불일치), `test/slt_proc`(834/1,304), `kill -9` 크래시 복구, `soaktest`, `tpcc-runtime`, 라이브 차등 퍼징(PG16 100.00% / SQL Server 99.84%, 값 불일치 0건).
- **Gate 7 (`scripts/verify_apps_gate7.py`, `4460afee`)**: `17/17 PASS` (`153.4s`).
- **업그레이드 스모크 검증**: `v0.99.1` WiredTiger/WAL 데이터 디렉토리 및 기존 `salt:sha256` `auth.json`을 `v0.99.2`로 열어 데이터 보존 및 로그인 시 자동 업그레이드 확인.
