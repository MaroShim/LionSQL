# LionSQL Engineering Notes & Context Handover (`notes/`)

> - **최초 작성일**: 2026-10-03
> - **최종 갱신일**: 2026-11-06
> [English Version](README.md)

이 디렉토리는 다른 개발 환경(다른 머신, 새 세션)으로 이동했을 때, 새로운 AI 에이전트나 동료 엔지니어가 **코드와 공식 문서(`doc/`)만으로는 파악하기 힘든 개발 이면의 맥락, 기각된 대안(Negative Knowledge), 실전 주의사항(Pitfalls), 사용자의 엔지니어링 철학**을 즉시 동기화받을 수 있도록 정리한 영속적 지식 베이스(Shared Brain & Handover Notes)입니다.

---

## 1. 핵심 인지 체계 & 불변 원칙 (Core Philosophy & SSOT)

엔진 전반에 걸쳐 타협 없이 지켜져야 하는 핵심 불변식, 개발 철학, 위험 요소 및 전역 백로그 체계입니다.

* **[`ENGINEERING_CONTEXT.ko.md`](ENGINEERING_CONTEXT.ko.md)** (한국어)
  * **핵심 아키텍처 불변식(Core Invariants 8선)**: Dual-Parser, 인스턴스 격리, Non-Blocking MVCC/OCC, 단일 정적 바이너리, 제로 정규식 파싱 원칙.
  * **명시적 Spec-Out 철학**: 불필요한 레이어를 제거하고 YAGNI/KISS를 수호하기 위해 기각된 14대 기능과 그 이론적 배경.
* **[`TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md`](articles/TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md)** (한국어)
  * **사람도 AI도 믿지 않는다: 기계적 방어망(Gate)이 지탱하는 AI 시대의 초고신뢰 엔지니어링**: 생성형 AI 시대의 코드 생산성 폭증과 이에 수반되는 미세 정합성 균열(Heuristic Drift)을 방어하기 위해, 인간의 직관이나 AI의 지능 대신 15회차 극한 스펙 퍼징(33만 쿼리), 비트 단위 패리티 검증, 6대 릴리즈 게이트 등 냉혹한 기계적 방어망을 통해서만 무결성을 달성하는 엔지니어링 철학 백서.
* **[`PITFALLS_AND_TRICKS.md`](PITFALLS_AND_TRICKS.md)**
  * **코드베이스 내 암초 지도(Landmines & Fragile Spots)**: 순환 참조 방지 SPI 패턴, 샌드박스 소켓 격리, 원자적 파일 I/O 및 Decimal JSON 무결성.
* **[`TAXONOMY.ko.md`](TAXONOMY.ko.md)** (한국어)
  * **과제 식별 코드 체계 일람표**: 우선순위(`P1~P3`), 복합 쿼리 최적화(`VPERF`), 릴리스 게이트(`GA-REGEX`), 문법 완비(`S-1~S-7`) 마스터 인덱스.
* **[`WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md`](reports/WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md)** (한국어)
  * **WiredTiger 고동시성 락 직렬화 분석 및 4계층 봉인 포스트모텀**: `transaction_sync` 옵션으로 인한 96% 성능 급락(146k ➔ 4.8k TPS)의 C 라이브러리 내부 원인, MongoDB 실태 조사, 10회 연속 `kill -9` 100% 무손실 복구 실증 및 영구 재발 방지 4계층 잠금 체계.
* **[`HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](../doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md)** ([English](../doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.md))
  * **6대 골든 릴리즈 게이트 엔지니어링 신뢰성 철학**: 릴리즈마다 기계적으로 실행되는 6대 검증 게이트(단위, 13대 도메인 스모크, TPC-C 75만 tpmC, SLT 41만 쿼리, T-SQL 30대 스위트, SIGKILL 전원 차단 무손실 복구)가 어떻게 데이터베이스의 가치를 엔터프라이즈 미션 크리티컬 인프라로 격상시키는가에 대한 기술 백서.
* **[`DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md`](../doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md)** ([English](../doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md))
  * **4계층 아키텍처적 이중성의 자가 정답지화 및 6대 쌍대성 교차 검증 공식 명세서 (`ARCH-DUALITY-CROSS-VERIFICATION-1`)**: Dual-Wire (PGWire vs TDS), Dual-Storage (OCC vs WiredTiger MVCC), Dual-Parser (Pratt vs ANTLR4), T-SQL 프로시저(와이어 vs 인프로세스), 프로토콜 듀얼 패스(Simple vs Extended, Batch vs RPC), 플랜 캐시(Cold vs Hot) 6대 전수 검증 하네스.
* **[`PROTOCOL_EMULATION_BOUNDARIES.md`](../doc/internal/PROTOCOL_EMULATION_BOUNDARIES.md)**
  * **다중 프로토콜 에뮬레이션 경계**: TDS(1433), PGWire(5433), MySQL 호환 구문의 수용 범위와 중단 기준.
* **[`TSQL_COMPATIBILITY_MATRIX.ko.md`](../doc/TSQL_COMPATIBILITY_MATRIX.ko.md)** (한국어)
  * **T-SQL 호환성 전수 매트릭스 및 갭 분석**: 연산자, 프로시저 제어 구문, 커서, 내장 함수(100여종), 시스템 변수, 트랜잭션 옵션 전수 분석 및 미구현(Gap) 로드맵.
* **전역 로드맵 및 단일 진실 공급원 (SSOT Backlogs)**:
  * **[`TODO.md`](../TODO.md)**: 3단계 우선순위 실시간 엔지니어링 대시보드 (Sprint DB와 100% 동기화).
  * **[`ROADMAP.md`](../ROADMAP.md)**: 거시적 릴리즈 마일스톤(Phase 1~6) 및 아키텍처 진화 방향.

---

## 2. 1.0 릴리스 액티브 스프린트 (Release Gates & Active Audits)

LionSQL 1.0 정식 릴리스 품질 완성을 위해 현재 집중 진행 중인 전수 감사 및 무결성 강화 프로젝트입니다.

* **[`PRE_RELEASE_AUDIT_PLAN.ko.md`](plans/archive/PRE_RELEASE_AUDIT_PLAN.ko.md)**
  * 전 소스코드 135단계 듀얼 AI(Gemini × Claude) 크로스 감사 마스터 플랜 및 13대 도메인 매트릭스 (`AUDIT-135-DUAL-REVIEW`).
* **[`PRE_RELEASE_AUDIT_FINDINGS.ko.md`](reports/PRE_RELEASE_AUDIT_FINDINGS.ko.md)**
  * 135단계 전수 감사 과정에서 발굴된 실측 결함 누적 매트릭스 (135/135 완주, 총 134건 결함 기록 완료).
* **[`PRE_RELEASE_AUDIT_TRIAGE.ko.md`](reports/PRE_RELEASE_AUDIT_TRIAGE.ko.md)**
  * 1단계/2단계 전수 감사 발굴 206건 결함 분류(P0~P3) 및 1.0 필수 패치 37선 확정 보고서 (`AUDIT-TRIAGE-POST`).
* **[`P0_AUDIT_COMPREHENSIVE_RETROSPECTIVE.ko.md`](reports/P0_AUDIT_COMPREHENSIVE_RETROSPECTIVE.ko.md)**
  * 1.0 전수 감사 P0 (Must Fix 37선) 전량 완치 종합 회고 및 엔지니어링 포스트모템 (5대 도메인 결함 분석, 5대 핵심 아키텍처 피벗, Negative Knowledge 및 0-Race 품질 백서).
* **1.0 P0 핵심 아키텍처 플랜 & 심층 분석 백서**:
  * **[`P0_01_04_FLATRECORD_BINARY_LAYOUT_AND_SCHEMA_EVOLUTION_PLAN.ko.md`](plans/archive/P0_01_04_FLATRECORD_BINARY_LAYOUT_AND_SCHEMA_EVOLUTION_PLAN.ko.md)**: FlatRecord 힙 오프셋 충돌 해소(`slot[7]` 격리 태그) 및 `ALTER TABLE ADD COLUMN` 스키마 에볼루션 아키텍처.
  * **[`P0_03_WAL_FAIL_CLOSED_CRASH_RECOVERY_PLAN.ko.md`](plans/archive/P0_03_WAL_FAIL_CLOSED_CRASH_RECOVERY_PLAN.ko.md)**: WAL 비정상 절삭 방지 및 4-State MECE Fail-Closed 복구 아키텍처 (`Invariant 9`, `ADR-027`).
  * **[`P0_06_07_09_RBAC_SECURITY_AND_PERSISTENCE_PLAN.ko.md`](plans/archive/P0_06_07_09_RBAC_SECURITY_AND_PERSISTENCE_PLAN.ko.md)**: RBAC 익명 관리자 백도어 제거, 명시적 DENY 우선권 보장 및 `auth.json` 원자적 영속화.
  * **[`P0_08_CDC_OUTBOX_AT_LEAST_ONCE_BACKPRESSURE_PLAN.ko.md`](plans/archive/P0_08_CDC_OUTBOX_AT_LEAST_ONCE_BACKPRESSURE_PLAN.ko.md)**: CDC Outbox 외부 브로커 전송 실패 시 무음 폐기 방지 및 지수 백오프 백프레셔 (`ADR-026`).
  * **[`P0_10_34_REPLICATION_CDC_LOSSLESS_STREAMING_PLAN.ko.md`](plans/archive/P0_10_34_REPLICATION_CDC_LOSSLESS_STREAMING_PLAN.ko.md)**: CDC Lossless Bridge 2단계 핸드오버 및 복제 브로드캐스터 Fail-Closed 슬로우 레플리카 격리 (`[RULE:NonBlockingSink]`, `[RULE:ExplicitError]`).
  * **[`P0_11_12_13_OPERATOR_BOUNDED_WORKMEM_GUARD_PLAN.ko.md`](plans/archive/P0_11_12_13_OPERATOR_BOUNDED_WORKMEM_GUARD_PLAN.ko.md)**: 쿼리 실행 오퍼레이터(CUBE 12차원 상한, Window/MergeJoin 64MB WorkMem 실시간 추적) 유계 메모리 가드레일 (`[RULE:BoundedBuffers]`).
  * **[`P0_15_WAL_ARCHIVE_ATOMIC_ROTATION_PLAN.ko.md`](plans/archive/P0_15_WAL_ARCHIVE_ATOMIC_ROTATION_PLAN.ko.md)**: WAL 아카이브 회전 중 신규 트랜잭션 Truncate 절삭 방지 및 원자적 세그먼트 스왑 아키텍처.
  * **[`P0_16_RESTORE_ATOMIC_ROLLBACK_AND_FK_TOPOSORT_PLAN.ko.md`](plans/archive/P0_16_RESTORE_ATOMIC_ROLLBACK_AND_FK_TOPOSORT_PLAN.ko.md)**: 백업 복원 실패 시 원본 스냅샷 원자적 롤백 및 Kahn 외래키 위상 정렬 복원 아키텍처.
  * **[`P0_18_19_DML_STREAMING_AND_FAIL_CLOSED_ROLLBACK_PLAN.ko.md`](plans/archive/P0_18_19_DML_STREAMING_AND_FAIL_CLOSED_ROLLBACK_PLAN.ko.md)**: MERGE 문 PK 다이렉트 스트리밍(5만 행 유계 상한) 및 DML 스캔 중 I/O 에러 시 Fail-Closed 원자적 롤백.
  * **[`P0_23_DECIMAL_FIXED_POINT_PRECISION_PLAN.ko.md`](plans/archive/P0_23_DECIMAL_FIXED_POINT_PRECISION_PLAN.ko.md)**: 금융 DECIMAL/NUMERIC/MONEY 고정소수점 타입의 IEEE 754 Float 강등 오매핑 차단 및 임의 정밀도 보존.
  * **[`P0_26_SESSION_DISCONNECT_ROLLBACK_AND_DRAIN_PLAN.ko.md`](plans/archive/P0_26_SESSION_DISCONNECT_ROLLBACK_AND_DRAIN_PLAN.ko.md)**: 네트워크 단절 시 트랜잭션 최우선 롤백 및 DDL 데드락 방지 세션 드레인 아키텍처.
  * **[`P0_27_35_WIRE_AND_HTTP_BOUNDED_PAYLOAD_LIMIT_PLAN.ko.md`](plans/archive/P0_27_35_WIRE_AND_HTTP_BOUNDED_PAYLOAD_LIMIT_PLAN.ko.md)**: TDS/PGWire 64MB 패킷 프레임 상한 및 HTTP Chunked 스트림 32MB 바디 제한 DoS 방어벽.
  * **[`P0_29_GO_SYNC_POOL_SLICE_LEAK_POSTMORTEM.ko.md`](reports/P0_29_GO_SYNC_POOL_SLICE_LEAK_POSTMORTEM.ko.md)**: Go `sync.Pool` 슬라이스 용량 비대화 실측 및 잔류 포인터 GC 누수 박멸 포스트모템 (`[RULE:ZeroAllocation]`).
  * **[`P0_30_TRANSACTION_SESSION_CONCURRENCY_DEBATE.ko.md`](reports/P0_30_TRANSACTION_SESSION_CONCURRENCY_DEBATE.ko.md)**: 세션 동시성 격착, Lock Scope Shrinking 및 서브쿼리 교착 차단 심층 기술 토론.
  * **[`IN_MEMORY_OCC_DELETE_INSERT_ANOMALY_POSTMORTEM.ko.md`](reports/IN_MEMORY_OCC_DELETE_INSERT_ANOMALY_POSTMORTEM.ko.md)**: 동일 트랜잭션 내 동일 키 DELETE 후 INSERT 시 위양성 쓰기 충돌(`Scope-005`) 포스트모템 및 Mutation Coalescing 아키텍처.
  * **[`P0_31_RLS_AST_ISOLATION_AND_DYNAMIC_SQL_PLAN.ko.md`](plans/archive/P0_31_RLS_AST_ISOLATION_AND_DYNAMIC_SQL_PLAN.ko.md)**: RLS 순수 AST 구조적 결합 테넌트 격리 및 `sp_executesql` $O(N)$ Single-Pass 선형 스캐너 아키텍처.
  * **[`P0_32_NESTED_TRANSACTION_ACID_PLAN.ko.md`](plans/archive/P0_32_NESTED_TRANSACTION_ACID_PLAN.ko.md)**: 중첩 트랜잭션 조기 물리 커밋 방지 및 T-SQL `@@TRANCOUNT` ACID 원자성 수호 아키텍처 (`Invariant 6`).
  * **[`P0_33_36_SETOP_MATERIALIZATION_AND_REST_STREAMING_PLAN.ko.md`](plans/archive/P0_33_36_SETOP_MATERIALIZATION_AND_REST_STREAMING_PLAN.ko.md)**: 집합 연산(`UNION/EXCEPT`) LazyTuple 조기 구체화 누락 결과셋 증발 방지 및 REST API 단일 윈도우 스트리밍.
  * **[`P0_37_SESSION_CRON_PANIC_AND_ISOLATION_PLAN.ko.md`](plans/archive/P0_37_SESSION_CRON_PANIC_AND_ISOLATION_PLAN.ko.md)**: 크론 자식 프로세스 환상 탈피, 전사 세션 글로벌 패닉 완충망(`[RULE:PanicRecovery]`) 및 동시성 격리 아키텍처.
* **[`REGULAR_EXPRESSION_REFACTORING_PLAN.ko.md`](plans/archive/REGULAR_EXPRESSION_REFACTORING_PLAN.ko.md)**
  * LionSQL 전역 정규식 완전 박멸 및 결정론적 토크나이저 전환 단일 SSOT 종합 계획서 (`GA-REGEX-DDL-1` ~ `GA-REGEX-FINAL-3`, `SEC-PGWIRE-PARAM-1`).
* **[`DOCUMENTATION_SYSTEM_UPGRADE_PLAN.ko.md`](plans/archive/DOCUMENTATION_SYSTEM_UPGRADE_PLAN.ko.md)**
  * LionSQL 공식 문서 및 엔지니어링 지식 체계 10대 핵심 고도화 마스터 플랜 (`DOC-REVAMP-10`).
* **[`DURABILITY_VERIFICATION_PLAN.ko.md`](plans/archive/DURABILITY_VERIFICATION_PLAN.ko.md)**
  * 킬 테스트(SIGKILL 즉시 복구), 소크 테스트, 개밥 먹기(Dogfooding) 기반 실전 운영 내구성 검증 계획서.
* **[`PRE_1.0_FINAL_SAFETY_NET_AUDIT_PLAN.ko.md`](plans/archive/PRE_1.0_FINAL_SAFETY_NET_AUDIT_PLAN.ko.md)** / **[`PRE_1.0_FINAL_SAFETY_NET_AUDIT_REPORT.ko.md`](reports/PRE_1.0_FINAL_SAFETY_NET_AUDIT_REPORT.ko.md)**
  * LionSQL 1.0-GA 정식 릴리스 직전 4대 도메인(와이어/코디네이터/스토리지/VDBE) × 4대 결함 분류 체계 정밀 정적 전수 감사 계획서 및 17대 콜드 패스 방어벽 보강 완료 보고서 (`AUDIT-FINAL-SAFETY-NET-1`).

---

## 3. 도메인별 심층 설계 계획서 (Architecture & Execution Plans)

엔진의 각 핵심 서브시스템별 설계 및 리팩토링 명세서입니다.

### 3.1. 스토리지 엔진 & 고동시성 트랜잭션 (Storage & OCC)
* **[`IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md`](plans/archive/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md)**: In-Memory OCC 최적화 역사, WiredTiger 초격차 추월, 104만 tpmC 아키텍처 및 Option A 플랫 레코드 하드닝 (`OCC-HYPER`).
* **[`FLAT_RECORD_RELIABILITY_PLAN.ko.md`](plans/FLAT_RECORD_RELIABILITY_PLAN.ko.md)**: 포인터 없는 플랫 레코드 인코딩의 안정성 및 디코딩 신뢰성 검증 계획서.
* **[`LAZY_DECODING_P2_PLAN.ko.md`](plans/archive/LAZY_DECODING_P2_PLAN.ko.md)**: 레코드 전체 언패킹 비용을 없애는 칼럼 단위 지연 디코딩(Lazy Decoding) 설계 계획서.
* **[`PERF_REGRESSION_RECOVERY_AND_GATE_PLAN.ko.md`](plans/archive/PERF_REGRESSION_RECOVERY_AND_GATE_PLAN.ko.md)**: 키 래치 완전 제거를 통한 160k TPS 회귀 복구 및 CI 성능 게이트 구축 계획서.

### 3.2. 쿼리 엔진, 옵티마이저 & 파서 (Engine, Planner & Parser)
* **[`VDBE_BYTECODE_DIRECTORY.ko.md`](../doc/internal/VDBE_BYTECODE_DIRECTORY.ko.md)**: **VDBE & 16-Byte 바이트코드 마스터 디렉토리** — 1세대(Goja 폐기)부터 4세대(218k TPS Lock-Free 달성)까지의 진화 타임라인, 카테고리별 문서 맵(ISA, 2-Tier 라우팅, 극한 튜닝 백서, Babelfish 검증), 소스 코드 패키지 가이드.
* **[`QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`](../doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md)**: 단순 질의(VDBE)와 복합 관계대수(CBO)를 분리하는 영구 불변 2-Tier 쿼리 실행 엔진 아키텍처 명세서.
* **[`ARCH_VDBE_ROUTING_1_PLAN.ko.md`](plans/archive/ARCH_VDBE_ROUTING_1_PLAN.ko.md)**: AST 및 Dialect 타입 기반 2-Tier 쿼리 라우팅 정규화 계획서 (`ARCH-VDBE-ROUTING-1`).
* **[`VIRTUAL_CATALOG_REFACTORING_PLAN.ko.md`](plans/archive/VIRTUAL_CATALOG_REFACTORING_PLAN.ko.md)**: 가상 카탈로그(`pkg/catalog/virtual` & `sqlexec_dbcc`) 구조 통합, 830줄 단일 테이블 이관, Zero-Alloc One-Pass 절 스캐너(`SplitSelectClauses`) 및 보일러플레이트 리팩토링 아키텍처 (`REFACTOR-VIRTUAL-CATALOG-1`).
* **[`AST_CATALOG_ROUTING_REFACTORING_PLAN.ko.md`](plans/archive/AST_CATALOG_ROUTING_REFACTORING_PLAN.ko.md)**: 심볼 테이블 및 AST 기반 구조적 카탈로그 라우팅 리팩토링 검증 보고서 (527ns 실측).
* **[`LARGE_JOIN_OPTIMIZATION_PLAN.ko.md`](plans/archive/LARGE_JOIN_OPTIMIZATION_PLAN.ko.md)**: 10개 이상 테이블 조인 최적화 및 공집합 조기 탈락 설계 계획서 (`OPT-LARGE-JOIN-1`).
* **[`PLANNER_SLIMMING_AND_PURE_AST_TRANSITION_PLAN.ko.md`](plans/archive/PLANNER_SLIMMING_AND_PURE_AST_TRANSITION_PLAN.ko.md)**: 플래너 슬림화 및 순수 AST 전환 설계 계획서 (`PLANNER-SLIM-1`, `PLANNER-AST-1`).
* **[`VDBE_VM_EXTREME_OPTIMIZATION_PLAN.ko.md`](plans/archive/VDBE_VM_EXTREME_OPTIMIZATION_PLAN.ko.md)**: VDBE 바이트코드 VM 아키텍처 진화(1~4세대) 및 극한 성능 튜닝 백서 (4-Way Unrolling, `vmFrame` 풀링, 16-Byte ISA 트레이드오프, 218k TPS 실측).
* **[`MICRO_HOTPATH_ZERO_ALLOC_TUNING_PLAN.ko.md`](plans/MICRO_HOTPATH_ZERO_ALLOC_TUNING_PLAN.ko.md)**: 6대 마이크로 아키텍처 제로 할당 핫패스 튜닝 계획서 (`PERF-VDBE-FRAME-SLIM-1`, `PERF-WAL-ZERO-ALLOC-1`, `PERF-WT-ROW-DIRECT-1` 등).
* **[`WRITABLE_CTE_BYTECODE_LOWERING_PLAN.ko.md`](plans/archive/WRITABLE_CTE_BYTECODE_LOWERING_PLAN.ko.md)**: 쓰기 가능한 CTE(Writable CTE)를 VDBE 바이트코드로 직접 컴파일하는 Lowering 설계.
* **[`SQL_PARSER_HARDENING_PLAN.ko.md`](plans/archive/SQL_PARSER_HARDENING_PLAN.ko.md)**: 리터럴 오염 방지 및 세미콜론 절단 방지를 위한 SQL 파서 하드닝 계획서.

### 3.3. 와이어 프로토콜 & 네트워킹 (Wire & Protocols)
* **[`SERVER_PIPELINE_PERFORMANCE_OPTIMIZATION_PLAN.ko.md`](plans/archive/SERVER_PIPELINE_PERFORMANCE_OPTIMIZATION_PLAN.ko.md)**: 소켓 수신부터 VDBE 및 WAL 적응형 그룹 커밋에 이르는 서버 수직 파이프라인 최적화 마스터 플랜.
* **[`SINGLE_PAGE_HTML_WEB_SERVER_PLAN.ko.md`](plans/archive/SINGLE_PAGE_HTML_WEB_SERVER_PLAN.ko.md)**: 단일 정적 바이너리 내장 웹 스튜디오 및 SPA 서빙 아키텍처 계획서 (`WEB-SPA-1`, 공식 가이드: [`doc/WEB_APP_HOSTING_GUIDE.ko.md`](../doc/WEB_APP_HOSTING_GUIDE.ko.md)).
* **[`MODULAR_ARCHITECTURE_PLAN.ko.md`](plans/archive/MODULAR_ARCHITECTURE_PLAN.ko.md)**: TDS/와이어 레이어 인터페이스 불변 파일 분리 및 모듈러 아키텍처 평가 계획서 (`TDS-MOD-1`).

---

## 4. 실전 앱 연동 & 무결성 실측 검증 보고서 (Verification Reports)

실제 오픈소스 서비스 및 표준 벤치마크 스위트를 통해 검증된 실측 엔지니어링 보고서입니다.

### 4.1. 10대 프로덕션 오픈소스 애플리케이션 E2E 검증
* **[`METABASE_INTEGRATION_REPORT.ko.md`](reports/METABASE_INTEGRATION_REPORT.ko.md)**: Metabase BI 듀얼 프로토콜 연동, MBQL 비주얼 쿼리 빌더 및 집계/시계열 100% 무오류 검증.
* **[`VAULTWARDEN_INTEGRATION_REPORT.ko.md`](reports/VAULTWARDEN_INTEGRATION_REPORT.ko.md)**: Vaultwarden (Rust Diesel ORM) 47개 마이그레이션 및 Bitwarden REST API 연동 완료.
* **[`ANSWER_INTEGRATION_REPORT.ko.md`](reports/ANSWER_INTEGRATION_REPORT.ko.md)**: Apache Answer Q&A 35개 테이블 생성 및 Identity 자동 발급 E2E 검증.
* **[`GITEA_INTEGRATION_REPORT.ko.md`](reports/GITEA_INTEGRATION_REPORT.ko.md)**: Gitea 듀얼 프로토콜 연동 및 116개 테이블 실전 E2E 검증 완료.
* **[`WOODPECKER_AND_VIKUNJA_INTEGRATION_REPORT.ko.md`](reports/WOODPECKER_AND_VIKUNJA_INTEGRATION_REPORT.ko.md)**: Woodpecker CI 및 Vikunja 재귀 CTE, 복합 OR 인덱스 분기 검증.
* **[`GRAFANA_INTEGRATION_REPORT.ko.md`](reports/GRAFANA_INTEGRATION_REPORT.ko.md)**: Grafana 785개 마이그레이션 완주, 봉투 암호화(`BYTEA`) 및 대시보드 연동 검증.
* **[`CASDOOR_INTEGRATION_REPORT.ko.md`](reports/CASDOOR_INTEGRATION_REPORT.ko.md)**: Casdoor 44개 테이블 자동 생성, 복합 PK 및 OIDC/RBAC E2E 검증.
* **[`IOTA_ERP_INTEGRATION_REPORT.ko.md`](reports/IOTA_ERP_INTEGRATION_REPORT.ko.md)**: IOTA SDK ERP 연동, `pgx/v5` 바이너리 프로토콜 완비 및 47개 마이그레이션 관통.
* **[`UMAMI_INTEGRATION_REPORT.ko.md`](reports/UMAMI_INTEGRATION_REPORT.ko.md)**: Umami 웹 분석 플랫폼 연동 검증 보고서.
* **[`BABELFISH_INTEGRATION_REPORT.ko.md`](reports/BABELFISH_INTEGRATION_REPORT.ko.md)**: AWS Babelfish T-SQL 저장 프로시저 호환성 검증 보고서.

### 4.2. 표준 벤치마크 및 장기 부하 실측
* **[`SLT_FULL_SUITE_100_PERCENT_REPORT.ko.md`](reports/SLT_FULL_SUITE_100_PERCENT_REPORT.ko.md)** ([English](reports/SLT_FULL_SUITE_100_PERCENT_REPORT.md))
  * SQLite 공식 SQLLogicTest (SLT) 107개 풀세트(551,217 쿼리) 100% 무결점 통과 실측 보고서 및 8대 심층 엔진 결함 완치 기록.
* **[`SOAK_TEST_1H_VERIFICATION_REPORT.ko.md`](reports/SOAK_TEST_1H_VERIFICATION_REPORT.ko.md)**
  * 1시간 장시간 고부하(72만 ops / 39.3만 커밋) 실측 검증, `SQLSTATE 40001` 충돌 처리 및 WiredTiger 500MB 캐시 수렴 분석 보고서.
* **[`COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md`](plans/archive/COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md)**
  * SSB (Star Schema Benchmark) 및 Mini TPC-H 5대 대표 쿼리 실측, DuckDB/ClickHouse 비교 분석 및 1.0 완료 동결 보고.

---

## 5. 엔지니어링 포스트모텀 & 네거티브 지식 (Postmortems & Negative Knowledge)

실전 장애 극복 과정에서 얻은 교훈, 사각지대 분석 및 아키텍처 불변성을 지키기 위해 의도적으로 기각된 평가서입니다.

* **[`SPEC_OUT_DECISIONS.ko.md`](../doc/SPEC_OUT_DECISIONS.ko.md)**
  * LionSQL 21대 기각 결정(Negative Knowledge) 전용 카탈로그 (PL/pgSQL 중복 인터프리터, XML DML, 분산 2PC, Wasm UDF, MySQL 고유 DML, 인메모리 압축, Delta WAL, 중간 컬럼 DROP 등 21개 항목의 이론적 기각 사유 및 표준 대체안 집대성).
* **[`DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md`](../doc/DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md)**
  * DuckDB 스타일 편의 문법(`SELECT * EXCLUDE`, `FROM <table>;`) 및 MySQL 추가 호환 구문의 기각 사유와 불변 경계 평가 (오타 침묵 방지 및 RDBMS 엄격성 수호).
* **[`EMPTY_IN_PREDICATE_EVALUATION_PLAN.ko.md`](plans/EMPTY_IN_PREDICATE_EVALUATION_PLAN.ko.md)**
  * `WHERE col IN ()` 빈 괄호 평가 허용 여부에 대한 분석, 1.0 엄격 에러 유지 및 무분별한 토글 플래그 배제 원칙.
* **[`ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md`](reports/ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md)**
  * Gitea XORM 실전 연동 중 노출된 결함 원인 분석 및 "인간 작성 SQL vs ORM 기계 생성 SQL" 테스트 사각지대 영구 분석.
* **[`TDS_RPC_POSITIONAL_MAPPING_POSTMORTEM.ko.md`](reports/TDS_RPC_POSITIONAL_MAPPING_POSTMORTEM.ko.md)**
  * TDS RPC `sp_executesql` 파라미터 해석 리그레션 분석, Beekeeper Studio 접속 오류 규명 및 위치 기반(Ordinal Positional) 폴백 복원 포스트모텀.
* **[`GROVE_HOTSPOT_POSTMORTEM_AND_ASSETS.ko.md`](reports/GROVE_HOTSPOT_POSTMORTEM_AND_ASSETS.ko.md)**
  * Grove 핫스팟 최적화 과정에서 도출된 핵심 자산(VDBE 슬롯 인덱싱, OCC vs WT 역할 분담, 락 컨보이/OS 타이머 퀀텀 실체) 심층 포스트모텀.

---

## 6. Post-1.0 후보 과제 & 역사적 아카이브 (Post-1.0 & Archives)

* **[`POST_1.0_CANDIDATES.ko.md`](POST_1.0_CANDIDATES.ko.md)**
  * LionSQL Post-1.0 기술 과제 풀 (사전 기술 분석 완료 및 온디맨드 채택 대기 목록).
* **[`POST_1_0_CORE_MODULES_REFINEMENT_PLAN.ko.md`](POST_1_0_CORE_MODULES_REFINEMENT_PLAN.ko.md)**
  * 핵심 4대 모듈(Validator/Binder, Tx Module, Storage, Wire Protocol) 10대 정밀 튜닝 및 리소스 경계 강화 설계서.
* **[`POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN.ko.md`](POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN.ko.md)**
  * 원시 바이트 필터링, 수식 평탄화, 16-버킷 스필 조인, Morsel 병렬 조인 4단계 쿼리 가속 설계서.
* **[`MATERIALIZED_VIEW_VIRTUAL_ALIAS_PLAN.ko.md`](plans/MATERIALIZED_VIEW_VIRTUAL_ALIAS_PLAN.ko.md)**
  * Materialized View 가상 뷰 알리아스 방식 도입 설계 (Post-1.0 이관 확정, `FEAT-MATVIEW-ALIAS-1`).
* **[`POST_1.0_VECTOR_TIMESERIES_PLAN.ko.md`](plans/POST_1.0_VECTOR_TIMESERIES_PLAN.ko.md)**
  * HNSW 벡터 인덱스 및 시계열 압축 청크 아키텍처 설계 계획서.
* **[`OFFLINE_DOCS_PACKAGING_PLAN.ko.md`](plans/OFFLINE_DOCS_PACKAGING_PLAN.ko.md)**
  * 배포 패키지 오프라인 문서 번들링 및 내장 뷰어 설계 계획서 (`PKG-OFFLINE-DOCS-1`).
* **[`BABELFISH_STORED_PROCEDURE_SLT_PLAN.ko.md`](plans/archive/BABELFISH_STORED_PROCEDURE_SLT_PLAN.ko.md)**
  * AWS Babelfish T-SQL Stored Procedure 전용 SLT 테스트 스위트 구축 계획서.
* **공식 릴리즈 노트 아카이브 (`notes/release_notes/`)**:
  * **[`RELEASE_NOTES_v0.95.0.ko.md`](release_notes/RELEASE_NOTES_v0.95.0.ko.md)** ([English](release_notes/RELEASE_NOTES_v0.95.0.md)): LionSQL v0.95.0 공식 릴리즈 노트 (Dedicated Semantic Binder 100% Fail-Closed 차단벽 완비, 15회차 극한 스펙 퍼징 33.6만 쿼리 0 결함 무결성 인증, TPC-C 런타임 30,000+ TPS 혁신, 2-Tier CBO 조인 지능 Selinger DP + 10+ Min-Card Greedy, Star Schema SSB 가속).
  * **[`RELEASE_NOTES_v0.94.0.ko.md`](release_notes/RELEASE_NOTES_v0.94.0.ko.md)** ([English](release_notes/RELEASE_NOTES_v0.94.0.md)): LionSQL v0.94.0 공식 릴리즈 노트 (6대 쌍대성 교차 검증 하네스 확립, 14개 라운드 라이브 엔진 전수 감사 500+ 결함 완치, 세션 트랜잭션 관리자 하드닝, Canonical sqlutil 표준화).
  * **[`RELEASE_NOTES_v0.93.0.ko.md`](release_notes/RELEASE_NOTES_v0.93.0.ko.md)** ([English](release_notes/RELEASE_NOTES_v0.93.0.md)): LionSQL v0.93.0 공식 릴리즈 노트 (Dual-AI 사전 릴리스 적대적 감사 및 22개 결함 완치, Zero-Tampering 오라클 4계층 봉인, 6대 오픈소스 드라이버 코퍼스 100% 정합성, 모델 B 논리 3단계층 공식화).
  * **[`RELEASE_NOTES_v0.92.0.ko.md`](release_notes/RELEASE_NOTES_v0.92.0.ko.md)** ([English](release_notes/RELEASE_NOTES_v0.92.0.md)): LionSQL v0.92.0 공식 릴리즈 노트 (37선 P0 전수 결함 완치, WiredTiger 고동시성 락 해제, TPC-C 역대 최고 성능).
  * **[`RELEASE_NOTES_v0.91.0.ko.md`](release_notes/RELEASE_NOTES_v0.91.0.ko.md)** ([English](release_notes/RELEASE_NOTES_v0.91.0.md)): LionSQL v0.91.0 공식 릴리즈 노트 (단일 바이너리 내장 SPA 웹 서버, 전역 정규식 박멸).
* **역사적 아카이브 디렉토리 (`notes/archive/`)**:
  * 100% 구현 완료되어 설계 의도 및 검증 이력을 보존하기 위해 보관된 과거 13개 계획서(Windows 데몬 분리, Forward-only 커서, 단일 CLI 통합 등) 및 원본 백로그는 **[`notes/archive/README.md`](archive/README.md)**를 참조하십시오.
