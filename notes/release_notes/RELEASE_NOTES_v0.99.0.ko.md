# LionSQL v0.99.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.99.0.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.99.0.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.0.md))

> - **작성일**: 2026-12-26
> - **릴리즈 버전**: `v0.99.0` (Pre-1.0 릴리즈 후보: 72시간 장기 검증, 100만 tpmC, 전역 린트 게이트 및 도구 호환성)
> - **마일스톤 테마**: **72시간 연속 검증(Soak / `-race` Chaos / Fuzz), 1,000,222 tpmC 달성, `nilerr`/`errcheck` 전역 CI 차단, `txPool` 이중 롤백 안전성, VS Code `mssql` / SSMS SMO 호환성**

---

## 1. 릴리즈 하이라이트

LionSQL `v0.99.0`은 `v0.98.0` 이후 **68개 이상의 커밋**을 통합한 1.0 직전 최종 안정화 및 실측 검증 릴리즈입니다.

- **TPC-C 100만 tpmC 돌파 & WiredTiger 92.7만 tpmC 달성 (Gate 5, 2W / 10워커 / 5초)**:
  - **In-Memory OCC (`memory`)**: **`1,000,222.75 tpmC`** (`36,984.93 TPS`, `185,058` 커밋 Tx, `0.00%` abort)
  - **WiredTiger MVCC (`wiredtiger`)**: **`927,389.62 tpmC`** (`34,418.01 TPS`, `172,570` 커밋 Tx, `0.00%` abort)
  - PGWire/TDS 직결 VDBE 파라미터 슬롯 바인딩, TDS 응답 경로 `SkipRowMaps` / `res.Values` 적용, Top-N `EstimateTupleSize` 지연 및 `singleFloatKey` 고속 경로가 반영되었습니다.

- **72시간 연속 장기 검증 완료 (0 Race, 0 Discrepancy)**:
  - 종합 리포트: [`doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md`](../../doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md) ([English](../../doc/LONG_HORIZON_VERIFICATION_REPORT.md))
  - **24시간 `memengine` 소크** (`TestCompact_VarLenUpdateFragmentationAndSoak`): `86,400.11s`, `0` 에러.
  - **24시간 `wiredtiger` 소크** (`cmd/soaktest`): `17,276,547` ops, `9,429,987` 커밋, `SUM(balance)=1000000`, RSS/고루틴/FD/p99 누수 비율 `1.00x`, `0` 에러.
  - **12시간 `-race` 카오스 감사** (`CHAOS-INVARIANT-AUDIT-1`): `mem` `47,499,244` ops / `720` 감사(`6h0m0.097s`), `wiredtiger` `11,047,299` ops / `720` 감사(`6h0m0.837s`), 데이터 레이스 `0`건, 불변성 위반 `0`건.
  - **12시간 차분 및 와이어 프로토콜 퍼징** (`FUZZ-LONG-HORIZON-PARITY-1`): `468,831` 테이블, `11,376,837` 쿼리(`263.4 QPS`, `12h0m0.378s`), 불일치 `0`건.

- **트랜잭션 안전성 및 동시성 강화**:
  - `memengine` `txPool`이 `*memengine.Transaction` 포인터 대신 내부 `*txScratch` 컨테이너만 풀링하도록 전환하고, `sessionTxWrapper.Rollback()`에 `rolledBack atomic.Bool` 가드를 추가해 이중 롤백으로 인한 활성 트랜잭션 오염 가능성을 제거했습니다 (`22000d67`).
  - `RowLockQueue` 콜드 스타트 버스트 재시도 상한을 `+12`/`+16`에서 `+48`로 확장해 24워커 경합 시 불필요한 `SQLSTATE 40001`을 해소했습니다.
  - `Engine.mu` → `WTSession.mu` 락 계층을 유지한 채 `WTTx` 쓰기 C-커서 연산을 `sess.mu`로 직렬화했습니다.

- **보안 감사 결함 14건 전량 수정 (`3643ec8b`, `5a232991`)**:
  - **엔진 / 프로시저 권한 격리 (`#1`, `#14`)**: `runtime.WithCallerUser`로 호출자 `User`를 VM 쿼리 콜백에 전파(하드코딩 `sa` 제거), 인증 활성화 시 `CREATE`/`DROP PROCEDURE|FUNCTION|TRIGGER`에 `checkObjectDDLPermission` 적용(`sa`/`dbo`/`postgres`/`admin` 슈퍼유저 유지), `execProcedureCall` `auth.PrivExecute` 검사 및 `returnVar` `CoerceAndSetVarLocked` 타입 강제 적용.
  - **API / RLS / 공유 스트림 격리 (`#2`–`#4`, `#6`–`#10`, `#12`)**: `/api/realtime` `ListRule`·`ViewRule` 이중 검사(비슈퍼유저 DDL/빈-테이블 이벤트 차단), 장기 SSE/CDC 스트림 토큰·API 키 폐기 재검증(`streamAuthRechecker`), `PATCH`/`PUT` 대소문자 중복 JSON 키 거부 및 병합 레코드 선검증, 자격증명 우선순위 단일화(`extractRequestCredentials` / `resolveRequestPrincipal`), CDC `consumer_id` 호출자/테넌트 네임스페이스 분리, CSV Export RLS `recordToJSONMap` 적용, `unquote()` 이중 언이스케이프 제거, `SubstituteAuthTokens` `\'`/큰따옴표 처리, 3-Tier DB/스키마 식별자 보존(`dbo.users == users` 유지).
  - **스토리지 / WAL / CGo 경계 (`#5`, `#11`, `#13`)**: `FixedRowSize`/`ValidateRowSize`/`IndexSchema.Validate` 포화 `int64` 계산 및 `MaxColumnsPerTable` 검사, `EncodeRowToBuffer` 증분 `MaxRowSize` 검사, WiredTiger CGo 배치 헬퍼(`sz > cap - written`, `__int128`, `outNeedCap <= MaxRowSize`) 경계 검사, `appendWALRecordBinary`/`writeFrame` `uint32` 및 64MB 프레임 상한 검사.

- **무음 에러 삼킴 전역 차단 (`HARDEN-LINT-SWALLOW-V099-1`)**:
  - 저장소 전반의 `nilerr`, 프로덕션 `errcheck`, `staticcheck S1005` 이슈를 전량 해소하고 `ci-lint.yml`에서 전역 강제 게이트로 고정했습니다.
  - `pkg/engine`(`70.0%`), `pkg/backup`(`72.6%`), `pkg/planner`(`66.3%`), `pkg/storage`(`58.3%`), `pkg/proc/runtime`, `pkg/wire/tds` 단위/회귀 테스트 커버리지를 확대했습니다.

- **클라이언트 도구, SQL 방언 및 릴리즈 자동화**:
  - **VS Code `mssql` & SSMS SMO**: `handleSsmsServerPropertiesBatch` 컬럼 정렬 보완, `sys.columns`/`sys.all_columns`의 `generated_always_type` 및 `graph_type` 노출, `sys.tables` 템플릿 DB 제외, `sys.columns.is_nullable` bool 반환 적용.
  - **Binder / Validator & VDBE**: `execRawDMLViaQueryExecutor`에서 `f.getStorageVarsMap()` 및 `@@ROWCOUNT` 전파, 일반 파생 테이블 스코프(`ScopeLocalOnly`)와 `APPLY`(`ScopeAllowOuter`) 분리, T-SQL 숫자 변환 오류 `Msg 245` 통합(256바이트 미리보기).
  - **패키징 & 릴리즈 위생**: Linux/Windows 빌드에서 `CGO_ENABLED=1` + `-tags wiredtiger` 필수화(`31e5987d`), `release.yml`에 `.deb` 패키지 빌드·업로드 추가(`353a2b86`), `scripts/release.sh`에 `--skip-build` 추가 및 `--dry-run` 빌드 생략 정리(`e0a3c799`).

---

## 2. 세부 변경 사항

### 2.1. 성능
- PGWire / TDS 직결 VDBE 파라미터 슬롯 바인딩 추가 (`d70f4f6b`).
- TDS 응답 경로 `SkipRowMaps` 및 `res.Values` 적용 (`a73dc0ab`).
- Top-N `EstimateTupleSize` 지연 평가 및 `singleFloatKey` 고속 경로 추가 (`3ca3aa17`).

### 2.2. 스토리지, 트랜잭션 및 정확성
- `memengine` `*txScratch` 풀링 전환 및 `sessionTxWrapper.Rollback()` `atomic.Bool` 가드와 회귀 테스트 추가 (`22000d67`).
- `RowLockQueue` 콜드 스타트 버스트 재시도 상한 `+48` 확장 (`22000d67`).
- `WTTx` 쓰기 C-커서 연산 `sess.mu` 직렬화 (`893675bb`) 및 락 계층 보존 (`569056fe`).
- 자동 eviction `threads_max` 상한 `20` 적용 (`08d526a8`).
- `HARDEN-REVIEW-V099-1` Batch 1~5 완료 (tx/WAL/스키마 한도, 세션 락 계층, DDL 롤백, 숫자 오버플로, 파서 우선순위, ANTLR UTF-8, `JSON_OBJECTAGG`, `WindowIterator` PG/RANGE, 가상 카탈로그 OID/타입, 인증 격리, TDS/PGWire 경계 검사, `TRY/CATCH` 내부 `GOTO` 차단, `10M` VM 스텝 가드).
- T-SQL `COALESCE` / 숫자 변환 오류 `Msg 245` 통합 (`e2f6d7c4`, `b862cdb9`, `a794e991`).
- SQL Server 문자열 내장 함수 엣지 케이스 정합화 (`d29c2dd7`): `CHARINDEX('', ...)` → `0`, `STUFF(..., NULL)` 구간 삭제, `SPACE(-1)` → `NULL`, `TRANSLATE` 길이 불일치 → `Msg 9828`; 158케이스 라이브 SQL Server 패리티 매트릭스 추가 (`TestE2E_MSSQL_BuiltinFunctionParityMatrix`, `146/158`, `92.41%`, `SQRT(-1)`/`ASIN(2)`/`ACOS(-2)` 의도된 `Msg 3623` 주석화 `6f44a850`).

### 2.3. 와이어 프로토콜, 문서 및 릴리즈 엔지니어링
- SSMS/DBeaver/Beekeeper/DbGate 와이어 메타데이터 E2E 및 Gate 5 SSB OLAP 점검 추가 (`9f7289fe`).
- SMO Server Properties 컬럼 정렬 및 `sys.all_columns` 플래그 수정 (`5288102d`).
- 신규 연동에 PGWire 권장 및 MSSQL 클라이언트 문서에서 VS Code `mssql` 확장 우선 권장 (`02215138`, `4785c215`, `e985a189`, `9562c7b5`).
- 72시간 장기 검증 리포트 추가 및 Gates 1–6 / SLT 리포트 `v0.99.0` 실측값 갱신 (`ad195f8e`, `3894ebbb`).
- `doc/assets/` 및 `scripts/promo/`에 프로모션 영상/GIF/HTML 씬 리소스 추가 (`c21072f4`).
- `scripts/release.sh`에 `--skip-build` 추가, `--dry-run` 시 빌드 생략 및 `--help` 동기화 (`e0a3c799`).

---

## 3. 검증 및 릴리즈 게이트 (`v0.99.0` 기준선)

- **Gate 0 (Dual-AI 사전 감사)**: 통과 (`notes/reports/AUDIT_v0.99.0_CONSOLIDATED.ko.md`, 미해결 P0/P1 `0`건).
- **Gate 0.2 (Zero-Tampering Oracle)**: 통과 (`.slt` 및 corpora 무변경 확인).
- **Gate 1 (단위, Binder, 보안, E2E 및 Spec Defects `-race`)**: 통과 (`Gate 1.1` Binder `-race`, `Gate 1.2` `TestSecurity_*` 및 핵심 동시성 패키지 `-race`, `test/e2e`, `test/spec_defects`, 레이스 `0`건).
- **Gate 2 (듀얼 엔진 전체 스위트 & 라이브 스모크)**: `memory` `13/13` PASS (`22,544` TPC-C Tx); `wiredtiger` `13/13` PASS (`16,813` TPC-C Tx); `psql` 8개 메타커맨드 스모크 OK; `-auth=true` `/api/health` 200 및 비인증 `/api/tables` 401 OK.
- **Gate 3 (SLT & 프로토콜 Fuzz)**: SLT `90/90` 파일, `2,629` 구문, `380,184` 쿼리(불일치 `0`건); `test/slt_proc` PASS; `spec_fuzz -protocol=true` (`5s`, 4w) PASS (불일치 `0`건).
- **Gate 4 (Tx Rigor, Crash & Soak)**: `TestTxRigor_` `-race` PASS; `crashtest` `memory` `3/3`, `wiredtiger` `3/3`; `soaktest` (`5s`) PASS (`0` 에러).
- **Gate 5 (`tpcc-runtime`, 2W / 10워커 / 5초 & `ssb`)**: `memory` `1,047,044.45 tpmC` (`38,549.52 TPS`, `192,925` Tx, `0.00%` abort); `wiredtiger` `938,032.20 tpmC` (`34,823.92 TPS`, `174,199` Tx, `0.00%` abort); SSB `sf 0.001` `31.51 ms` (`memory`) / `22.23 ms` (`wiredtiger`).
- **Gate 6 (`/api/health` & `speckit-oracle`, 1분)**: PG16 `10,924` ops (`99.97%` 통과, 값 불일치 `0`건, 오류 차이 `0.03%`); MSSQL `8,757` ops (`99.81%` 통과, 값 불일치 `0`건, 오류 차이 `0.19%`).
