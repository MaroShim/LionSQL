# LionSQL vs SQL Server 아키텍처 비교 및 Post-1.0 싱글 머신 스케일업 개선 플랜

> - **최초 작성일**: 2026-12-09
> - **최종 갱신일**: 2026-12-17
> - **대상 마일스톤**: Post-1.0 (`v1.1.0+` / 1.0 LTS 이후; Item 1~4는 `v0.97` 선행 구현 완료)
> - **상태**: In Progress (Item 1~4 **DONE**, Item 6 **PENDING**, Item 5/7/8 **Spec-Out**)
> - **목적**: Microsoft SQL Server와의 아키텍처 대조를 통해 LionSQL의 장점은 유지하면서 싱글 머신 스케일업(고코어 · 대용량 RAM · NVMe · 대용량 데이터셋) 관점에서 투자 대비 효과가 가장 큰 현실적 개선 과제를 정의한다.

---

## 1. 아키텍처 비교: LionSQL vs Microsoft SQL Server

| 계층 / 영역 | Microsoft SQL Server | LionSQL (현재 구현 기준) | 핵심 차이 및 시사점 |
| :--- | :--- | :--- | :--- |
| **스토리지 및 동시성** | 8KB 페이지 B-Tree + 2PL 잠금(Lock Manager / Lock Escalation) 또는 RCSI | **Dual Engine**: `WiredTiger` MVCC B+Tree / `memengine` 샤딩 OCC (`tableShard` + `_pad [32]byte`) + **Non-Blocking Reads** (`GEMINI.md` Invariant 3) | LionSQL은 읽기 잠금과 락 에스컬레이션이 없어 읽기/쓰기 상호 블로킹이 없음 |
| **메모리 관리** | **Max Server Memory** 단일 풀에서 Buffer Pool, Plan Cache, Memory Grant를 통합 배분 | Go 힙(`pkg/execution/governor.go`, 물리 RAM 65% `GOMEMLIMIT`) + WiredTiger C 캐시·`eviction` 스레드 자동 스케일링(`ResolveAutoWTCacheSize`, `ResolveAutoEvictionThreads`) | 두 엔진 모두 물리 RAM/CPU에 비례해 자동 산정됨(명시 지정 시 오버라이드 가능) |
| **스케줄링 및 실행** | **SQLOS** (코어별 스케줄러, Cooperative Yield, Resource Governor, Memory Grant) | Go 런타임 + `GatherIterator` 병렬 스캔/해시조인/집계 + `semWorkers` + OLAP 병렬 워커 상한 분리(`olap_worker_cap_test.go`) | OLTP 단건 슬롯을 보호하면서 병렬 OLAP 동시성 상한을 별도 제어 |
| **플랜 캐시 및 통계** | Ad-hoc + Stored Proc 통합 Plan Cache + 변경량 임계치 기반 **Auto-Update Statistics** | VDBE `PlanCache`(프로시저) + `PreparedSelectPlan`/`PreparedDMLPlan` + `AutoAnalyzer` 변경량 기반 자동 통계 갱신(`RecordNonWALMutation`) | 프로시저/Prepared 재사용 및 비동기 자동 통계 갱신 지원 (Ad-hoc 리터럴 정규화는 Spec-Out) |
| **디스크 스필 (Spill)** | `tempdb`에 Sort, Hash Join, Spool 통합 스필 | `Sort` 디스크 스필(`sort_spill_test.go`) 지원, `HashJoinIterator`는 `work_mem`(기본 64MB) 초과 시 중단(`pkg/execution/join.go`) | 정렬은 디스크 스필이 가능하나 대용량 조인은 `work_mem` 한계에 걸림 |
| **DB 격리 및 운영** | 물리 DB 분리(`.mdf`/`.ldf`) + `tempdb` | **단일 커널 + 논리 3계층 키(`__db_<db>_<schema>_<table>`)** + 테이블별 `DURABILITY` / `TTL_COLUMN` + `CompactTable` / `VACUUM` 온라인 공간 회수 | LionSQL은 2PC 없이 로컬 크로스 DB 조인이 빠르고 무수정 운영 튜닝 및 온라인 `VACUUM` 공간 회수 지원 |

---

## 2. 이미 구현된 기반 (중복 착수 방지)

본 플랜은 아래 이미 구현된 기능을 전제로 하며, 중복 구현을 피한다:
1. `memengine` 테이블 내부 샤딩 락 (`pkg/storage/memengine/table_data.go` `tableShard`, `_pad [32]byte`).
2. `GatherIterator` 기반 병렬 스캔 / 병렬 Hash Join / 병렬 로컬 집계 (`pkg/execution/gather.go`, `pkg/execution/join.go`).
3. `Sort` 외부 디스크 스필 (`pkg/execution/sort_spill_test.go`).
4. 물리 RAM 65% 기반 `MaxMemory` / `GOMEMLIMIT` 자동 산정 (`pkg/execution/governor.go`).
5. WiredTiger `WTCacheSize`/`eviction` 자동 스케일링, `AutoAnalyzer` 자동 통계 갱신, OLAP 병렬 워커 상한 분리, `CompactTable`/`VACUUM` 온라인 공간 회수 (아래 Item 1~4 완료).

---

## 3. Post-1.0 현실적 개선 과제 (ROI 순)

SQL Server의 무거운 SQLOS나 2PL을 복제하지 않고, LionSQL 기존 모듈에 얇게 얹어 높은 체감 효과를 내는 항목을 단계적으로 구현한다.

### Item 1: WiredTiger `WTCacheSize` 및 `eviction` 스레드 자동 스케일링 (난이도: 하 / 효과: 매우 큼) — **[DONE]**
- **구현 완료**:
  - `ResolveAutoWTCacheSize`, `ResolveAutoEvictionThreads`, `BuildWiredTigerAutoOpenConfig`를 통해 물리 RAM(35% 기본, 최대 64G 상한) 및 CPU 코어 수 기반 `eviction` 스레드를 자동 산정한다.
- **검증**:
  - [`pkg/engine/scaleup_items_test.go`](../pkg/engine/scaleup_items_test.go) (`TestScaleUp_WTCacheAndEvictionAutoScaling`) 및 `pkg/storage/wiredtiger/wt_config_limits_test.go` 통과.

### Item 2: 변경량 기반 자동 통계 갱신 (`Auto-Update Stats`) (난이도: 하 / 효과: 큼) — **[DONE]**
- **구현 완료**:
  - `AutoAnalyzer` 및 `Coordinator.RecordNonWALMutation`으로 `INSERT/UPDATE/DELETE` 누적 변경 임계치 초과 시 백그라운드 비동기 `AnalyzeTable`을 트리거한다.
- **검증**:
  - [`pkg/engine/scaleup_items_test.go`](../pkg/engine/scaleup_items_test.go) (`TestScaleUp_RecordNonWALMutationTriggersAutoAnalyzer`) 통과.

### Item 3: OLTP vs 병렬 OLAP 워커 상한 분리 (`semWorkers` 2단 제한) (난이도: 하 / 효과: 큼) — **[DONE]**
- **구현 완료**:
  - [`pkg/execution/gather.go`](../pkg/execution/gather.go)에서 병렬 OLAP 워커 동시성 상한을 분리해 OLTP 단건 쿼리 슬롯 고갈을 방지한다.
- **검증**:
  - [`pkg/execution/olap_worker_cap_test.go`](../pkg/execution/olap_worker_cap_test.go) 통과.

### Item 4: WiredTiger 온라인 `compact` 연동 (공간 회수) (난이도: 하 / 효과: 중~큼) — **[DONE]**
- **구현 완료**:
  - `storage.TableCompactor` (`CompactTable`) CGo 래퍼 및 `VACUUM` 명령·`TTL_COLUMN` 스위퍼([`pkg/engine/ttl.go`](../pkg/engine/ttl.go)) 연동을 구현했다.
- **검증**:
  - [`pkg/engine/scaleup_items_test.go`](../pkg/engine/scaleup_items_test.go) (`TestScaleUp_VacuumCallsTableCompactor`) 통과.

### Item 5: Ad-hoc `SELECT` 경량 정규화 플랜 캐시 (Simple Parameterization) (난이도: 중 / 효과: 중~큼) — **[Spec-Out]**
- **결정 (Spec-Out)**: 현대 ORM(GORM, TypeORM, Prisma, ActiveRecord 등) 및 주요 클라이언트는 이미 Prepared Statement(`PreparedSelectPlan` / `PlanCache`)를 사용하므로 실익이 제한적인 반면, 리터럴 정규화 과정의 오치환(`ORDER BY 1`, `LIMIT`, 문자열 리터럴 등) 및 DDL 무효화 복잡도·오답 리스크가 커 `[RULE:RadicalKISS]`에 따라 Spec-Out한다.
- **현황**:
  - 프로시저용 `PlanCache`와 Prepared용 `PreparedSelectPlan`(`pkg/engine/prepared_select.go`)은 존재하나, 리터럴만 바꿔 반복 실행하는 Non-prepared `SELECT`는 매번 파싱/플래닝을 수행한다.
- **개선 내용**:
  - 단순 단건/범위 `SELECT ... WHERE col = <literal>` 패턴에 대해 리터럴을 바인드 슬롯으로 정규화한 뒤 경량 LRU 캐시(Bounded, DDL 시 무효화)에 플랜을 캐싱한다.
- **검증 계획**:
  - 반복 리터럴 `SELECT` 벤치마크 및 DDL(`ALTER TABLE`/`DROP INDEX`) 이후 캐시 무효화 정합성 테스트.

### Item 6: PGWire / TDS 응답 Zero-Map 직렬화 (난이도: 중 / 효과: 큼 - 네트워크 OLTP) — **[PENDING]**
- **현황**:
  - 인프로세스 VDBE 런타임(`tpcc-runtime`, ~33k TPS)과 네트워크 클라이언트-서버(`tpcc-client`, ~10.6k TPS) 간 처리량 격차의 상당 부분이 TCP 왕복 외에 `storage.Row` → `[]map[string]any` 변환 및 GC 할당에서 발생한다.
- **개선 내용**:
  - Prepared / 단건 `SELECT` 결과를 `map[string]any` 중간 할당 없이 `[]storage.Value`에서 곧바로 PGWire/TDS 스크래치 버퍼로 바이너리·텍스트 인코딩하는 Zero-Map 패스트패스를 도입한다.
- **검증 계획**:
  - `cmd/tpcc_client` (PGWire / TDS) 처리량 및 `allocs/op` 감소 측정, 프로토콜 대칭성 테스트(`pkg/wire`, `pkg/wire/tds`) 100% 통과 확인.

### Item 7: 정수 단일 PK `int64` 직결 경로 (`pk.String()` 제거) (난이도: 중 / 효과: 중~큼 - 고경합 OLTP) — **[Spec-Out]**
- **결정 (Spec-Out)**: `tableShard`, `activeWriters`, `tx.local`, `tx.changes`, `savepoint`, `WAL` 등 스토리지 전반이 `string` 키 단일 모델로 통합되어 있어 `int64` 전용 맵을 병렬 도입하면 버그 표면적과 유지보수 비용이 크게 증가한다. 인프로세스 처리량(~33k TPS)이 이미 네트워크 계층(~10.6k TPS) 대비 3배 이상이므로 ROI가 낮아 Spec-Out한다.
- **현황**:
  - 현재 핫패스(조회, 갱신, `activeWriters` 락 키, 샤드 해싱 등) 곳곳에서 정수 PK를 `pk.String()`(`strconv.FormatInt`)으로 문자열 변환해 `map[string]` 룩업을 수행한다.
- **개선 내용**:
  - 단일 `TypeInt` PK 테이블에 한해 문자열 변환 없이 `int64` 키로 직접 샤드 선택·조회·락 획득을 수행하는 전용 경로를 추가해 고동시성(100~200 워커) 구간의 힙 할당과 캐시 미스를 절감한다.
- **검증 계획**:
  - `cmd/tpcc_runtime` 100W/200W 및 `go test -bench` 기반 `allocs/op` 감소와 `-race` 무결성 검증.

### Item 8: 배치(벡터화) 스캔·필터·집계 평가 (난이도: 상 / 효과: 매우 큼 - OLAP/SSB) — **[Spec-Out]**
- **결정 (Spec-Out)**: 기존 행 기반 평가기(`pkg/proc/eval.go`)와 별개로 벡터화 평가기를 이중 유지하며 3VL NULL·정수 오버플로·PG/T-SQL 방언 차이를 100% 일치시키는 비용과 Fuzz 불일치 리스크가 과도하다. OLTP 중심 엔진인 LionSQL에서는 기존 병렬 `GatherIterator` 및 CDC/HTAP 연계를 유지하고 전면 벡터화는 Spec-Out한다.
- **현황**:
  - 현재 Volcano 실행 엔진은 행 단위(`Next()`)로 표현식을 평가하고 컬럼별 `storage.Value` 언박싱을 수행해, 대용량 풀스캔·필터·집계(SSB 등)에서 CPU 오버헤드가 크다.
- **개선 내용**:
  - 청크(예: 1,024행) 단위로 `int64`/`float64` 원시 슬라이스에 대해 단순 비교 필터 및 `COUNT`/`SUM`/`MIN`/`MAX` 집계를 일괄 평가하는 배치 연산자를 단계적으로 도입한다.
- **검증 계획**:
  - `cmd/ssb` 벤치마크(Q1~Q4) 처리 시간 단축 측정 및 `test/slt`, `test/spec_defects` 결과 100% 동등성 검증.

---

## 4. 보류 / 기존 별도 플랜 연계 항목 (Post-1.0 2차)

아래 항목은 이미 별도 플랜에서 다루고 있거나 구현 범위가 크므로 본 문서와 중복 작성하지 않고 기존 플랜을 참조한다:
- **Hash Join 디스크 스필 (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`)**: 전통적 2-Pass Grace Hash Join(`OLAP-OUT-OF-CORE-GRACE-HASH-JOIN-1`)은 Spec-Out되었으며, 고정 16-버킷 실속형 스필 조인 설계가 이미 [`SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md`](archive/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md) 및 [`POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md`](POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md) (Step 3)에 반영되어 있음.
- **WiredTiger 블록 기반 증분 백업 (`incremental` backup cursor)**: 데이터셋 규모 확대에 따라 별도 백업 고도화 과제로 검토.
