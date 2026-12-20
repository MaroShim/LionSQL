# LionSQL v0.98.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.98.0.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.98.0.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.98.0.md))

> - **작성일**: 2026-12-20
> - **릴리즈 예정일**: 2026-12-21
> - **릴리즈 버전**: `v0.98.0` (전수 완결성 감사 패치, 24시간 듀얼 엔진 소크 통과, Directus/GUI 호환성 및 성능 고도화)
> - **마일스톤 테마**: **24시간 듀얼 엔진 무중단 소크 테스트 통과, 전 시스템 P0/P1 결함 패치, Directus 12.6.0 / SSMS / Azure Data Studio / DbGate 호환성, Phase 3 부분 `GROUP BY` & `RawBatchCursor`, 100단계 블랙박스 UAT 자동화**

---

## 1. 릴리즈 핵심 하이라이트

LionSQL `v0.98.0`은 `v0.97.0` 이후 **180여 개 커밋**을 집대성한 릴리즈로, **24시간 연속 안정성 검증, 전수 보안·스토리지·실행기 결함 해결, 실전 GUI/ORM 호환성, OLAP/OLTP 처리량 향상**에 집중했습니다.

- **듀얼 스토리지 엔진 24시간 무중단 소크 테스트 통과**:
  - **In-Memory OCC (`memengine`)**: `TestCompact_VarLenUpdateFragmentationAndSoak` 통과 (`86,400.11s`, 에러 `0`건).
  - **WiredTiger (`cmd/soaktest`)**: `24시간` 연속 부하(`8` 워커, `200.0 ops/s`, `17,276,547` ops, 에러 `0`건, `9,429,987` 커밋, `SUM(balance)=1000000`)에서 RSS(`266,656 KB`)·고루틴(`28`)·FD(`32`)·p99 지연(`4.23ms`) 증가 비율 `1.00`으로 통과.

- **전 시스템 보안·스토리지·실행기 P0/P1 결함 해소**:
  - Tx/Savepoint, 스토리지, 실행기, 플래너, VDBE, PGWire/TDS, Auth/RBAC/RLS, 복제, 백업/PITR, CDC, 메일러, Web Studio, JS SDK 전반의 P0/P1 결함을 Red-Green TDD로 해결했습니다(`b3babfba`, `3bed098c`, `c50fe670`).
  - 클러스터 복제 빈 `Bearer` 인증 우회 차단, PGWire `COPY` / TDS `INSERT BULK` RBAC 강제, `CREATE USER ... FOR LOGIN ...` 프린시펄 매핑, `/api/cdc/stream` 및 `/export` RLS 필터링, `decodeBinaryArray` OOM 가드를 적용했습니다.
  - `TypeTime` 디코드(`IVal`/`TVal`), `TxReadCache` 테이블 정규화 및 구 `Row`/`Record` 무효화, `GatherIterator` 조기 종료 데드락, `SortIterator` 스필 타입 보존, `ANTI_NULL_AWARE` `MergeJoin` 차단, VDBE `SAVEPOINT`/`EXEC(@sql)`/`sp_prepare DEFAULT`/`CHARINDEX` 패닉을 수정했습니다.

- **실전 도구·ORM·프로토콜 호환성 확장**:
  - **Directus 12.6.0** PGWire(`:5433`) 및 MSSQL TDS(`:1433`) E2E 호환성, **GORM**/**`psql`**/**DBeaver** E2E 검증, **DbGate** PGWire `pg_class` 중복 제거, **Azure Data Studio / SSMS** SMO `TypeNText`/`TypeText`/`TypeImage` RPC 및 `sys.configurations` 지원을 추가했습니다.
  - PostgreSQL 배열 중첩 연산자(`&&`) 및 일반 `ANY()`/`ALL()` 배열 비교를 지원합니다.

- **OLAP/OLTP 성능 및 자동 검증 게이트 강화**:
  - `RawBatchCursor` / `WTCursor.NextRawBatch` C-Go 배치 페치(CGo 왕복 256배 절감), `GatherIterator` 워커 로컬 `GROUP BY` 부분 집계(`MaxWorkerLocalGroupByKeys = 8192`), WiredTiger 캐시(`~35%` RAM) 및 eviction 스레드 자동 스케일링, 온라인 `WT_SESSION.compact`, `WTTx.getTableLocked` 락 프리 불변 스키마 스냅샷(`tablesMapSnap`, 10W/100C WiredTiger `tpcc-runtime` **+10.0%** 향상 `925,930.75 tpmC`)을 반영했습니다.
  - **Web Studio Perf & Index Advisor Wizard**(`STUDIO-PERF-WIZARD-1`), **100단계 UAT 체크리스트 및 자동 실행기**(`scripts/uat_100.sh`, `scripts/uat_extended.sh`, 야간 Gate 2B 편입), `ci-lint.yml`(`golangci-lint`, `govulncheck`), 강화된 `speckit-oracle` 차등 퍼징(PG16 `99.93%` / SQL Server `99.74%`, 10분 실행 `Row/Value` 불일치 0건)을 구축했습니다.

---

## 2. 세부 변경 내역

### 2.1. 스토리지 · 트랜잭션 · 내구성
- **WiredTiger 락 프리 불변 스키마 스냅샷**: `WTTx.getTableLocked`에 `tablesMapSnap`(`atomic.Pointer`)을 도입해 트랜잭션당 `TableSchema.Clone()` 할당을 제거했습니다.
- **단일 노드 스케일업 & 온라인 컴팩션**: WiredTiger 캐시/eviction 자동 스케일링, `SessionPool` 60% 병렬 OLAP 상한, 비-WAL `AutoAnalyzer` 훅, 온라인 `WT_SESSION.compact`(`CompactTable`, `VACUUM`, `TTL` 스윕)를 추가했습니다.
- **코덱·캐시·복구 정합성**: `TypeTime` 튜플/Msgpack 디코드 복원, `TxReadCache` 갱신 정합성, WiredTiger 내림차순 인덱스 스캔 `\x00NULL` 경계 종료, `memengine` WAL/AOF/Savepoint 레이스 및 `WTTx.RollbackTo` UAF 수정, `archive_manifest.json` fail-closed 처리를 적용했습니다.

### 2.2. 쿼리 엔진 · 플래너 · VDBE · 내장 함수
- **병렬·분석 실행**: `RawBatchCursor` 슬랩 패킹과 워커 로컬 `GROUP BY` 부분 집계를 도입하고, `SortIterator` 스필 시 `Decimal`/`DateTime`/`Binary` 타입 보존, `GatherIterator` 데드락, `HashJoinIterator` 아레나 누수 및 `buildSide == "LEFT"` Bloom 키, `ANTI_NULL_AWARE` `MergeJoin`, `RIGHT`/`FULL` 조인 필터 조기 푸시다운을 수정했습니다.
- **평가기 단일화 & 정적 가드**: 레거시 3번째 AST 평가기(`pkg/proc/evaluator.go`)를 제거하고 `EvalCastData`로 통합했으며, SQL `strings.LastIndex(..., ".")` 23건 및 `strings.Split(..., ",")` 9건을 전면 제거(`HEUR-DOT-COMMA-SPLIT-1`)하고 VDBE/문자열 패닉 경로를 차단했습니다.
- **SQL 호환성**: PG `&&` / `ANY()` / `ALL()`, `VARCHAR` 인덱스 `LIKE` 시 `IndexOnlyScan` 비활성화, 파생 테이블 및 `SELECT INTO`의 `ColumnTypes` 전파를 추가했습니다.

### 2.3. 와이어 프로토콜 · 보안 · Web Studio · 운영
- **보안·인증·RBAC·RLS**: 재기동 시 관리자 비밀번호 보존, TDS RPC SQLi 차단, `DENY` 우선순위 강제, 클러스터 복제 빈 `Bearer` 차단, PGWire `COPY`/TDS `INSERT BULK` RBAC 강제, `FOR LOGIN` 유저 매핑, `RLSManager`/`APIKey` 테이블 정규화, `/api/cdc/stream` 및 `/export` RLS 적용, `validateAdminFilePath` 부모 심볼릭 링크 검사를 적용했습니다.
- **와이어 및 도구 호환성**: `storage.LookupErrorCode` 에러 코드 통합, 절단 프레임 `08P01` fail-closed, `decodeBinaryArray` OOM 가드, 빈 `VARCHAR(MAX)` PLP 4바이트 종료자 소비, DbGate 중복 제거, Azure Data Studio/SSMS RPC·`sys.configurations` 호환성을 반영했습니다.
- **Web Studio·SDK·복제**: Perf Wizard `authFetch` 수정, FK 모달 점프(`loadCurrentTable`) 및 `ForeignKeyDTO` 배지, 인증 백업/SSE, `lionsql.js` `exec()`/`record_change`/`X-API-Key`, `ReplicationClient.sendAck` 필드명(`node_id`/`acked_lsn`) 일치를 완료했습니다.

---

## 3. 검증 현황

- **전체 Go 테스트 스위트 (`go test -tags wiredtiger -p 2 ./...`)**: `test/slt`, `test/slt_proc`, `test/e2e`, `test/spec_defects`, `test/fault_injection` 포함 전 패키지 통과
- **24시간 소크 테스트**: `memengine` (`86,400.11s`) 및 `wiredtiger` (`17,276,547` ops) 모두 에러 0건, 리소스 누수 0건 통과
- **차등 오라클 (`speckit-oracle`, 10분 `-seed 0`)**: PG16 `99.93%` / SQL Server `99.74%` (`Row/Value` 불일치 0건)
- **인수 테스트 & 정적 분석**: `scripts/uat_100.sh` (`94 AUTO PASS / 6 MANUAL`), `scripts/uat_extended.sh` (`8/8 PASS`), `golangci-lint` (`0 issues`)
