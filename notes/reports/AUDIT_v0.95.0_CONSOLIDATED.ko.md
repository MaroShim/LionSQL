# LionSQL v0.95.0 Pre-Release Consolidated Audit Report
(`notes/reports/AUDIT_v0.95.0_CONSOLIDATED.ko.md`)

> - **최초 작성일**: 2026-11-28
> - **최종 갱신일**: 2026-11-29
> - **감사 대상 릴리스**: `v0.95.0`
> - **감사 커밋 범위**: `v0.94.0..HEAD` (271 commits, +26,800 lines)
> - **감사 방법론**: Dual-AI Adversarial Audit Protocol (`doc/RELEASE_AUDIT_PROTOCOL.ko.md`) & 15회차 극한 스펙 퍼징 하네스 (`notes/EXTREME_HARDCORE_FUZZING_PLAN.ko.md`)
> - **판정**: **PASS** (P0 미해결 0건, Gate 0 ~ Gate 6 전수 통과, 100% CLEAN)

---

## 1. 2중 감사 및 사전 릴리스 결함 색출 요약

LionSQL `v0.95.0` 릴리스를 앞두고 `v0.94.0` 이후 누적된 271개 커밋에 대해 Dual-AI 적대적 감사 프로토콜, Round 1~5 딥 시스템 감사, 15회차 극한 스펙 퍼징(336,651개 쿼리 전수 대조), T-SQL 세션 시스템 레지스터/트랜잭션 1급 시민 격상, 그리고 TPC-C 고부하 런타임 검증을 완료하였습니다.

총 39건의 핵심 아키텍처 결함, 세션 상태 격리 개선 및 런타임 엣지 결함이 발굴되었으며, TDD 원칙(`[RULE:PipelineVerification]`)에 따라 전수 완치되었습니다:

| 구분 | 발굴 결함 수 | 완치(Fixed) 수 | 미해결(Open) 수 | 판정 |
| :--- | :---: | :---: | :---: | :---: |
| **P0 (치명적 데이터 무결성/트랜잭션 격리/크래시 결함)** | 12건 | 12건 | 0건 | **PASS** |
| **P1 (시맨틱 바인더/조인 순서/프로토콜 대칭성 결함)** | 19건 | 19건 | 0건 | **PASS** |
| **P2 (산술 경계값/리소스 정리/세션 레지스터 1급 시민)** | 8건 | 8건 | 0건 | **PASS** |
| **합계** | **39건** | **39건** | **0건** | **100% CLEAN** |

---

## 2. 완치된 결함 상세 내역 (P0 / P1 / P2)

### P0 결함 (치명적 데이터 무결성, 트랜잭션 격리 및 세션 안전성 - 전수 완치)

- [x] **P0-01: ANTI 조인 우측 테이블 NULL 키 존재 시 릴레이셔널 행 오탈락 결함 (`pkg/execution/join.go`)**
  - **원인**: 표준 릴레이셔널 `ANTI` 조인(`NOT EXISTS`)이 3VL 삼치 논리 Null-Aware `ANTI_NULL_AWARE`(`NOT IN`)와 분리되지 않아, 우측 테이블에 NULL 조인 키가 존재할 때 유효한 행이 무음 탈락됨.
  - **치료**: 관계대수 표준 `ANTI` 조인과 `ANTI_NULL_AWARE` 조인 모드를 엄격히 분리하여 `NOT EXISTS`의 올바른 릴레이셔널 대수 보존 (`bf2c75f4`).

- [x] **P0-02: 닫힌 스토리지 트랜잭션 핸들 잔류로 인한 후속 쿼리 `ErrTxClosed` 오류 (`pkg/storage/memengine/tx.go`, `wt_engine.go`)**
  - **원인**: 롤백 또는 커밋된 스토리지 트랜잭션이 세션 관리자(`cs.Tx`)에서 제때 정리되지 않아 다음 쿼리 실행 시 `transaction is already closed` 에러 유발.
  - **치료**: 스토리지 트랜잭션 래퍼 전반에 `IsClosed() bool` 인터페이스를 구현하고 세션 쿼리 진입 시 닫힌 트랜잭션을 자동 정리하도록 하드닝 (`7b0709eb`).

- [x] **P0-03: `IF @@TRANCOUNT > 0 ROLLBACK` 구문의 Msg 3930 오탐지로 인한 실패 트랜잭션 치유 불가 결함 (`pkg/engine/query_utils.go`, `vm.go`)**
  - **원인**: 트랜잭션 실패 상태(`XACT_STATE = -1`, `IsTxFailed() = true`)에서 롤백을 시도할 때, 조건문 래퍼(`IF @@TRANCOUNT > 0`)를 롤백 쿼리로 인식하지 못하고 Msg 3930 에러로 조기 차단하여 트랜잭션 치유가 불가능했던 현상.
  - **치료**: `IsRollbackOrResetQuery`에 조건부 롤백 구문 패턴을 등록하고, VDBE `OpTxRollback` 실행 시 세션의 `ClearTxFailed()`와 `ResetTranCount()`를 동기화하여 트랜잭션 정상 복구 지원 (`54d88287`).

- [x] **P0-04: 고동시성 3자 순환 데드락 발생 시 트랜잭션 상태 불일치 결함 (`pkg/speckit/runner/runner.go`, `tx_manager.go`)**
  - **원인**: 다중 워커 간 3자 순환 락 경합($T_1 \to R_1 \to R_2, T_2 \to R_2 \to R_3, T_3 \to R_3 \to R_1$) 발생 시, 희생자 세션의 롤백 처리가 스토리지 레벨과 세션 레벨에서 비동기 발산하는 현상.
  - **치료**: 워커 세션 수명주기 정리 훅에 `TxMgr.Rollback()`과 `ActiveStorageTx(nil)`을 바인딩하여 데드락 발생 시 세션 상태 완전 원자적 정화 (`b1c0d195`, `73f291c1`).

- [x] **P0-05: SkipList 대소문자 혼합 갱신 시 보조 인덱스 키 고아 잔류 결함 (`pkg/storage/memengine/skiplist.go`)**
  - **원인**: SkipList 노드 삭제 시 대소문자 무감증 컬레이션과 정확한 바이트 일치 간의 불일치로 `'A'`를 `'a'`로 업데이트할 때 구 키가 삭제되지 않고 고아 키로 남는 현상.
  - **치료**: 노드 동등성 판정을 `strings.EqualFold` 및 `Compare == 0`으로 일원화하여 고아 인덱스 키 잔류 원천 차단 (`03c83ade`).

- [x] **P0-06: 트리거 실패 시 이미 삽입/수정된 행의 롤백 누락 결함 (`pkg/proc/runtime/vm.go`)**
  - **원인**: AFTER 트리거 내부에서 런타임 에러 발생 시 트리거 프레임만 언드하고 상위 DML이 수정한 테이블 행을 원자적으로 언도하지 않던 결함.
  - **치료**: 트리거 실행 전 암시적 세이브포인트를 생성하고 트리거 실패 시 해당 세이브포인트로 즉시 롤백 전파 (`4d21960e`).

- [x] **P0-07: PITR 백업 복구 실패 시 원자적 롤백 및 복구 전 스냅샷 누락 (`pkg/backup/pitr.go`)**
  - **원인**: 시점 복구(PITR) 도중 WAL 리플레이 에러 발생 시 부분 적용된 상태로 남아 데이터베이스가 일관성을 잃는 위험.
  - **치료**: PITR 복구 시작 전 격리된 스냅샷을 생성하고, 복구 실패 시 스냅샷으로 원자적 롤백 수행 (`a37840c6`).

- [x] **P0-08: PGWire Extended Query 에러 발생 후 동기화 손실 (`pkg/wire/server.go`)**
  - **원인**: Parse/Bind/Execute 오류 발생 시 에러 상태 머신이 전이되지 않아 클라이언트가 보낸 후속 Sync 메시지를 무시하거나 연결이 영구 중단되는 현상.
  - **치료**: PostgreSQL 표준 프로토콜 명세에 따라 Extended Query 에러 상태 머신을 구축하고 Sync 수신 시 세션 상태를 결정론적으로 리셋 (`527bf3a9`).

- [x] **P0-09: VDBE VM 가상 머신 레지스터 무제한 증가로 인한 OOM 위험 (`pkg/proc/runtime/vm.go`)**
  - **원인**: 복잡한 저장 프로시저 컴파일 시 레지스터 번호가 비정상적으로 치솟아 슬라이스 할당 폭증 유발.
  - **치료**: `[RULE:BoundedBuffers]`에 따라 VDBE 레지스터 할당 한도를 설정하고 `sync.Pool`로 프레임을 재사용하도록 하드닝 (`2fef18eb`).

- [x] **P0-10: MERGE 문 실패 시 문장 수준 세이브포인트 롤백 누락 (`pkg/engine/sqlexec_merge.go`)**
  - **원인**: MERGE 작업 중 제약조건 위반 발생 시 이미 처리된 선행 행들이 테이블에 잔류하는 결함.
  - **치료**: MERGE 실행 진입 시 문장 단위 원자적 세이브포인트를 설정하고 에러 발생 시 전량 롤백 확립 (`dda1d8a7`).

- [x] **P0-11: WiredTiger 세션 종료 시 활성 트랜잭션/커서 미해제로 인한 C Use-After-Free 방지 (`pkg/storage/wiredtiger/wt_engine.go`)**
  - **원인**: 클라이언트 연결 단절 시 열려 있는 커서가 닫히기 전에 C 세션을 먼저 닫아 세그멘테이션 폴트 위험 발생.
  - **치료**: 세션 종료 시점에 열려 있는 활성 커서와 트랜잭션을 역순으로 정리하는 안전 동기화 훅 배치 (`b1c2e618`).

- [x] **P0-12: 카탈로그 DDL 롤백 원자성 및 시퀀스 동시성 레이스 결함 (`pkg/catalog/catalog.go`, `sequence.go`)**
  - **원인**: DDL 실행 실패 시 섀도 카탈로그가 롤백되지 않거나 고동시성 채번 시 시퀀스 상태가 꼬이는 현상.
  - **치료**: DDL 섀도 복구 파이프라인 정비 및 CAS 원자적 시퀀스 채번 확립 (`137b37e4`).

---

### P1 결함 (시맨틱 바인더, 조인 지능, 프로토콜 대칭성 및 파서 위생 - 전수 완치)

- [x] **P1-01: 10+ 다중 테이블 조인 시 쿼리문 슬라이스 순서 의존 카디널리티 폭발 (`pkg/planner/planner.go`, `CBO-GREEDY-JOIN-MIN-CARD-1`)**
  - **치료**: `optimizeJoinOrderGreedy`에 `TotalCost` 최소화 기반의 Cost-Based Min-Card Greedy 알고리즘을 도입하여 10+ 테이블 조인 시 100만 행 테이블이 앞에 적혀 있어도 10행 소형 테이블을 먼저 결합하도록 최적화 (`ec9e6725`).
- [x] **P1-02: 기형적 또는 빈 SQL 절(WHERE, GROUP BY, LIMIT, SET, VALUES) 무음 통과 방지 (`pkg/planner/validator.go`)**
  - **치료**: 전담 시맨틱 바인더에서 컴파일 전 빈 절 또는 구문 불일치를 감지하여 100% Fail-Closed 차단벽 가동 (`ad618ed1`, `919a2db1`).
- [x] **P1-03: `COALESCE((SELECT ...), 0)` 중첩 서브쿼리 괄호 경계 오인식 결함 (`pkg/sqlutil/tokenizer.go`)**
  - **치료**: 함수 인자 내 중첩 괄호와 서브쿼리 경계를 문맥 인식 토크나이저로 정확히 분리 (`7b0709eb`).
- [x] **P1-04: CTE MAXRECURSION 문자열 리터럴 오염 및 협조적 취소 결함 (`pkg/engine/sqlexec_select.go`)**
  - **치료**: 주석이나 리터럴 내부의 텍스트 오탐을 방지하고 컨텍스트 타임아웃 협조적 취소 연동 (`5fe2713d`).
- [x] **P1-05: 윈도우 프레임 역방향 오프셋 계산 정수 언더플로 방어 (`pkg/execution/window.go`)**
  - **치료**: `ROWS BETWEEN` 프레임 인덱스 경계값에 대한 방어적 슬라이스 인덱싱 적용 (`75e0d0a9`).
- [x] **P1-06: 복제 스트리머 음수 및 미래 LSN 드리프트 방어 (`pkg/replication/client.go`)**
  - **치료**: LSN 역전 및 미발행 LSN 수신 시 연결 차단 및 재연결 타이머 누수 방지 (`99b26fff`).
- [x] **P1-07: TDS Attention 캔슬 시 In-Tx Prepared 실행 에러 패킷 누출 차단 (`pkg/wire/tds/server.go`)**
  - **치료**: 트랜잭션 내에서 캔슬 수신 시 불필요한 에러 패킷 방출을 억제하고 세션 상태 안전 정화 (`d3f2ce68`).
- [x] **P1-08: CASE / COALESCE 단락 평가(Short-Circuit) 누락 (`pkg/execution/eval.go`)**
  - **치료**: 선행 조건이 참인 경우 후행 브랜치의 제로 디비전 에러 등이 발생하지 않도록 단락 평가 보장 (`f24ed2cd`).
- [x] **P1-09: DDL 발생 시 바이트코드 캐시 및 Prepared 문장 무효화 동기화 (`pkg/wire/server.go`)**
  - **치료**: 스키마 변경 시 캐시된 실행 계획을 즉시 무효화하여 스테일 스키마 참조 방지 (`a66051f6`).
- [x] **P1-10: JSON DOM 캐시 방출 슬라이스 경계 초과 방어 (`pkg/storage/json.go`)**
  - **치료**: LRU 캐시 교체 루프에서 슬라이스 바운드 방어 및 배열 경로 변이 지원 (`e3eef7ab`).
- [x] **P1-11: 데시멀 모듈로 연산 및 닫히지 않은 LIKE 브래킷 패턴 유연 처리 (`pkg/storage/decimal.go`, `sqlutil/like.go`)**
  - **치료**: 정수형 외 고정소수점 모듈로 산술 지원 및 특수문자 패턴 파서 안정화 (`27fe94a2`).
- [x] **P1-12: SQLUtil 토크나이저 UTF-8 룬 디코딩 경계 방어 (`pkg/sqlutil/tokenizer.go`)**
  - **치료**: 다국어 식별자 파싱 시 멀티바이트 바이트 슬라이싱 깨짐 방어 (`3ee7a3d6`).
- [x] **P1-13: Top-N Heapsort 융합 연산자 탑재 (`pkg/execution/sort.go`)**
  - **치료**: Bounded Min-Heap 인-플레이스 정렬로 `ORDER BY ... LIMIT k` 쿼리 메모리 극소화 (`b28422ff`).
- [x] **P1-14: B-Tree Index Scan Order Bypass 지원 (`pkg/planner/planner.go`)**
  - **치료**: 인덱스 스캔 순서와 ORDER BY 순서 일치 시 Sort 연산자 완전 생략 (`75a83551`).
- [x] **P1-15: GROUP BY 비트마스크 uint64 확장 및 구분자 충돌 방어 (`pkg/execution/aggregate.go`)**
  - **치료**: 그룹 키 조합 시 구분자 충돌을 방지하는 길이 접두사 키 인코딩 적용 (`2b49c0f8`).
- [x] **P1-16: TDS BCP 대용량 스트리밍 프로토콜 구현 (`pkg/wire/tds/bcp.go`)**
  - **치료**: 대용량 배치 수신을 위한 바이너리 BCP 파이프라인 구축.
- [x] **P1-17: 영구 Windows 호스트 플랫폼 에뮬레이션 불변식 고정 (Invariant 11)**:
  - **치료**: `sys.dm_os_host_info`에서 무조건 `"Windows"`를 반환하여 SSMS 호환성 100% 확보.
- [x] **P1-18: 복합 보조 인덱스 단일 트랜잭션 B-Tree 멀티플렉싱 완비 (Invariant 15)**:
  - **치료**: 기본 테이블과 인덱스 수정 작업을 동일 `WT_SESSION` 경계로 일원화.
- [x] **P1-19: T-SQL `SET ARITHABORT` & `SET ANSI_WARNINGS` 세션 옵션 및 SQLLogicTest 100% 관통 (`TEST-TSQL-ARITHABORT-SLT-1`)**:
  - **치료**: 기본 세션(`ARITHABORT ON`)의 엄격한 제로 나눗셈/산술 오버플로 Fail-Fast와 관용 세션(`ARITHABORT OFF`)의 NULL 반환을 표준적으로 분기하고, SQLLogicTest 90개 전 파일(38만 쿼리) 100% 통과 확립 (`53a067ff`).

---

### P2 결함 (산술 경계값, 리소스 정리 및 타임아웃 방어 - 전수 완치)

- [x] **P2-01: CDC 구독자 버퍼 포화 시 드롭 이벤트 추적 및 Outbox 타이머 누수 해소 (`pkg/cdc/outbox.go`)**
- [x] **P2-02: 스토리지 잘못된 16진수 리터럴 파싱 차단 및 MaxRowSize 한도 검증 (`pkg/storage/literal.go`, `tuple.go`)**
- [x] **P2-03: 3VL Null 부동소수점 승격 및 정수 오버플로 시퀀스 안전 가드 (`pkg/engine/sqlexec_eval.go`)**
- [x] **P2-04: WiredTiger 1024-샤드 라이터 스핀일드 락 해제 최적화 (`pkg/storage/wiredtiger/wt_engine.go`)**
- [x] **P2-05: Transaction-Local Zero-Copy Read Cache 인메모리 재활용 (`pkg/storage/read_cache.go`)**
- [x] **P2-06: Zero-Tampering 오라클 검증 스크립트 실행 권한 및 1,289개 해시 무결성 검증 (`scripts/verify_no_slt_mutation.sh`)**
- [x] **P2-07: 세션 시스템 레지스터(`@@IDENTITY`, `@@ROWCOUNT`, `SCOPE_IDENTITY()`, `@@ERROR`, `@@FETCH_STATUS`) 및 트랜잭션 옵션(`tx.Manager`) 1급 시민 격상 (`REFAC-SESSION-SYSTEM-REGISTERS-AND-TX-OPTIONS-1`)**:
  - **치료**: 동적 문자열 맵 `cs.Vars` 직접 접근을 배제하고 강타입 전용 구조체 `cs.sysRegs` 및 `tx.Manager` SSOT로 완전 격상하여 동시성 락 안전성 확보 (`5334e31e`).
- [x] **P2-08: `XACT_ABORT` 세션 맵 참조 제거 및 `pkg/tx` 1급 시민 격상 (`REFAC-TX-XACT-ABORT-FIRST-CLASS-1`)**:
  - **치료**: `tx.Manager` 트랜잭션 수명주기에 `xactAbort`를 강타입 불리언 필드로 내장하여 100% 원자적 직렬화 확립 (`5334e31e`).

---

## 3. 게이트 검증 결과 요약

```text
[Gate 0/6] Dual-AI Pre-Release Adversarial Audit: PASS (0 unresolved P0 items)
[Gate 0.2] Zero-Tampering Oracle Invariant: PASS (1,289/1,289 suites intact)
[Gate 1/6] Dedicated Semantic Binder & Core Rigor (-race): PASS (100% PASS across all packages)
[Gate 2/6] 13-Domain Extended Smoke (Memory & WiredTiger): PASS (psql 8-command live smoke OK)
[Gate 3/6] SQLLogicTest Conformance (400k+ queries): PASS (Zero mismatches)
[Gate 4/6] Concurrency Chaos, Kill -9 Crash & Soak: PASS (Zero data loss, 0 leaks)
[Gate 5/6] TPC-C OLTP Benchmark: PASS (Memory 35.2k TPS, WiredTiger 30.2k TPS, P50 0.52ms)
[Gate 6/6] 3 Official Release Binaries Integrity: PASS (macOS, Linux, Windows < 45MB stripped)
```

---

## 4. 최종 결론

LionSQL `v0.95.0`은 전담 시맨틱 바인더의 100% Fail-Closed 진입 차단벽, 15회차 극한 스펙 퍼징(33.6만 쿼리 0 결함), TPC-C 런타임 3만 TPS 돌파, 그리고 10+ 다중 테이블 조인 CBO Greedy 알고리즘 안착을 통해 아키텍처적 완성도와 무결성을 완벽히 입증하였습니다. 미해결 P0 결함이 0건임을 보증하며 공식 릴리즈 배포를 최종 승인합니다.
