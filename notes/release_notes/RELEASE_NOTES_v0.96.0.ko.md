# LionSQL v0.96.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.96.0.ko.md`)

> - **최초 작성일**: 2026-12-06
> - **릴리즈 예정일**: 2026-12-07
> - **릴리즈 버전**: `v0.96.0` (Stability, Dialect Parity & Enterprise App Compatibility Release)
> - **마일스톤 주제**: **외부 PG16 / MSSQL 오라클 차등 검증(Gate 6) 정합성 달성, PostgreSQL 대소문자 구분(CS) / `NO PAD` / 3VL / TLP 인덱스 가드 완비, WiredTiger 커서 및 스냅샷 동시성 안정화, 10K+ 세션 풀링 및 `O(1)` PK 룩업 가속**

---

## 1. 릴리즈 하이라이트 개요

LionSQL `v0.96.0`은 `v0.95.0` 이후 누적된 대규모 아키텍처 개선과 외부 DB 오라클 기반 차등 퍼징(SpecKit Differential Fuzzing) 결과를 집약하여 **프로토콜 방언 정합성, 트랜잭션/스토리지 안정성, 엔터프라이즈 앱 호환성**을 집중 강화한 릴리즈입니다:

- **외부 PostgreSQL 16 / SQL Server(MSSQL) 차등 오라클 검증 (Gate 6)**:
  - `cmd/speckit_oracle` 기반 Gate 6 차등 검증 파이프라인을 구축하고, PG16(`COLLATE "C"`) 및 MSSQL(CI) 기준에서 99% 후반대의 높은 일치율과 값 불일치 0건 수준으로 정합성을 끌어올렸습니다.
  - PostgreSQL 방언(`DialectPostgres`)에서의 대소문자 구분(CS) 비교, `NO PAD` 후행 공백 보존, `INT32` 산술 오버플로, `25P02` 트랜잭션 에러 복구, `^` 거듭제곱 연산자 의미 분리를 정교화했습니다.

- **Collation, 3VL 및 플래너 인덱스 정합성 완비 (`spec_fuzz` TLP 0 결함)**:
  - `SortIterator`가 세션 방언의 Collation(CS vs CI) 및 `NULLS FIRST` / `NULLS LAST`를 정확히 준수하도록 수정하고, `predicateCanBeTrue`에서 항상 `UNKNOWN`인 술어가 잘못 폴딩되던 3VL 결함을 해소했습니다.
  - `pkg/planner/planner.go`에서 PG CS 모드의 `VARCHAR` 범위 스캔 시 CI 세컨더리 인덱스 오용을 차단하고, `=` 포인트 룩업은 힙 행 기반 CS 재검증으로 정확성을 보장하며 `bounds.go`의 `>=` / `<=` / `!=` fallback 오인 매칭을 수정했습니다.
  - `spec_fuzz` TLP 오라클 15초 4-워커 검증(5,577 테이블, 193,940 쿼리)에서 **0 Discrepancies**를 달성했습니다.

- **WiredTiger 스토리지 & 트랜잭션 동시성/복구 안정화**:
  - 활성 트랜잭션 중 `evictCursors`가 커서를 조기 close하던 문제를 지연 해제로 수정했습니다(`cb3f5bf2`).
  - `schemaEpoch` RWMutex 커밋 래치(`WT-COMMIT-SCHEMA-TOCTOU-LATCH-1`), 명시적 `isolation=snapshot` 강제(`0e631cef`), `session->truncate`의 O(1) drop+create + `EBUSY` fallback 전환(`7b93f430`), 모든 스캔 루프의 `cursor.Err()` 전파(`499cd323`)를 적용했습니다.
  - Elle 다중 Writer 시간 간격 검증, 3-Tier 카오스 테스트 1,152 시나리오, Savepoint 다중 DDL Undo 롤백 검증을 완료했습니다.

- **고동시성 세션 풀링 및 실행기 핫패스 가속**:
  - 10k+ 클라이언트 멀티플렉싱을 위한 bounded session pooling(`91517e2f`)과 단일 계층 spin/yield 충돌 재시도(`6f01a1f5`)를 도입했습니다.
  - PK 동등 조건 `O(1)` `GetRow` 푸시다운(`2e1b9e9b`), `ReadOnly BeginTx`의 CoW `atomic.Pointer` 카탈로그 스냅샷(`53b1e8fe`), `ProjectIterator`/`WindowIterator` 정수 슬롯 사전 캐싱으로 핫패스 오버헤드를 절감했습니다.

---

## 2. 영역별 세부 변경 사항

### 2.1. 방언 정합성 및 프로토콜 (PostgreSQL / T-SQL / Wire)
- **PostgreSQL 호환성**:
  - `ILIKE`, `NOT ILIKE` 및 POSIX 정규식 연산자(`~`, `!~`, `~*`, `!~*`) 지원
  - `CREATE/ALTER/DROP SEQUENCE` 및 `nextval`, `currval`, `setval`, `lastval`, `pg_catalog`/`information_schema` 메타 반영
  - `~`, `#` 비트 XOR 및 `^` 거듭제곱 분리, `INT32` 오버플로 및 `COALESCE`/`NULLIF` 타입 검증(`42883`) 강화
  - `PGWire` Extended Query / `PreparedPlan` 방언 전파 및 `pgx` / `lib/pq` 호환성 보강
- **T-SQL / TDS 호환성**:
  - 재귀 CTE 델타, TVF, DCL, `UNION`/`ORDER BY`, `CHAR(N)`/`BINARY(N)` 패딩, `CONVERT` 스타일 유지
  - `DEFAULT VALUES`, `OUTPUT DELETED`, `SCOPE_IDENTITY`, `@@ROWCOUNT`, `COUNT_BIG`/`STDEV`/`VAR`, `TOP WITH TIES`, `ERROR_NUMBER() = 8134` 정합성 수정
  - `TDS` 7.x/8.0 혼합 `COALESCE` 타입 승격 및 `TypeBitN`/`TypeIntN` 메타데이터 정밀화

### 2.2. 쿼리 플래너 및 실행기
- `pkg/planner/planner.go`: PG CS 세션에서 `VARCHAR` 세컨더리 인덱스 range scan 제외, `IndexOnlyScan` 비활성화, `FilterCond` CS 재검증 유지
- `pkg/planner/bounds.go`: `strings.LastIndex(cond, "=")` fallback의 `>=`/`<=`/`!=` 오인 매칭 차단
- `pkg/execution/sort.go`, `eval.go`: 방언별 Collation 및 `NULLS LAST` 정렬, `NO PAD` 공백 비교, `CastExpr` 에러 전파 개선
- `pkg/execution`: `ProjectIterator` / `WindowIterator` 정수 슬롯 사전 바인딩

### 2.3. 스토리지, 트랜잭션 및 검증 체계
- **WiredTiger**: `evictCursors` 활성 트랜잭션 보호, `schemaEpoch` RWMutex, `isolation=snapshot` 일관성 강제, Linux amd64/arm64 정적 라이브러리 벤더링(`11.3.1`)
- **검증 및 회귀 테스트**:
  - `go test -tags wiredtiger ./...` 전체 패키지 통과(PGWire/DualWire SLT 방언 분기 처리 포함)
  - `go test -tags wiredtiger -race ./pkg/... ./cmd/... ./tools/...` 전체 통과 (0 data race)
  - 12시간 WiredTiger 소크 테스트 리포트 및 `v0.96.0` 통합 감사 리포트([`AUDIT_v0.96.0_CONSOLIDATED.ko.md`](file:///Users/maro/Projects/SQLion/notes/reports/AUDIT_v0.96.0_CONSOLIDATED.ko.md)) 반영

---

## 3. 업그레이드 및 참고 사항
- 본 릴리즈는 기존 `v0.95.0` 데이터 디렉터리 및 WiredTiger/OCC 포맷과 호환됩니다.
- 내일(`2026-12-07`) 최종 태깅 시 `pkg/config/version.go`의 `Version`이 `0.96.0`으로 확정됩니다.
