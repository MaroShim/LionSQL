# LionSQL ➔ v1.99.0 VDBE 핫패스 골든 스윗스팟 확장 계획서 (VDBE Hot-Path Expansion Plan)

> - **Status**: DONE (Archived)
> **문서 식별자**: `notes/VDBE_HOTPATH_EXPANSION_PLAN.ko.md`  
> **타겟 마일스톤**: `v1.99.0` (`v1.1.0`에서 장기 후보군으로 연기, 2026-12-02 재평가)  
> **우선순위**: P1 | **도메인**: Execution / VM  
> **관련 문서**: [`doc/internal/BOUND_AST_AND_DEDICATED_BINDER_SPEC.ko.md`](../../doc/internal/BOUND_AST_AND_DEDICATED_BINDER_SPEC.ko.md), [`doc/internal/PHYSICAL_TABLE_FORMAT.ko.md`](../../doc/internal/PHYSICAL_TABLE_FORMAT.ko.md)  
> **작성일**: 2026-11-25 | **갱신일**: 2026-12-02 | **상태**: Deferred (`v1.99.0`)

---

## 1. 추진 배경, 현행 구현 현황 및 연기 사유

### 1.1 현행 코드베이스 기준 이미 해결된 것 vs 남은 실질 타겟 (2026-12-02 재평가)
본 계획서 초안 작성(`2026-11-25`) 이후, 코어 엔진에 파싱·플래닝 캐시 및 PK 단건 우회 경로가 이미 안착되면서 **기존 목표 중 상당 부분은 Volcano 우회/캐싱으로 이미 해결**되었습니다.

1. **이미 해결된 것 (중복 구현 불필요)**
   - **파싱/플래닝 재사용**: `ExecutePreparedSelectPlan`(`pkg/engine/prepared_select.go`) 및 `GetOrCompile`(`pkg/engine/sqlexec_prepare.go`)을 통해 Prepared 쿼리와 저장 프로시저의 파싱·플래닝 비용은 이미 제거됨.
   - **단일 테이블 PK 동등 조회**: `ExecutePointLookup`(`pkg/engine/sqlexec_pointlookup.go`)이 Volcano CBO 자체를 우회해 스토리지를 직접 조회함.
   - **저장 프로시저 및 제어문**: `pkg/proc` VDBE 바이트코드 VM으로 이미 실행 중(`OpPointSelect`, `OpIndexScan`, `OpInsert/Update/Delete` 등 고수준 옵코드 포함).

2. **아직 Volcano를 타고 있는 것 (VDBE 화의 실질 타겟)**
   - **Prepared 인덱스 범위 스캔**: `WHERE idx >= ? ORDER BY ... LIMIT k`처럼 PK 동등 비교가 아닌 범위 조회는 여전히 Volcano 경로를 탐.
   - **Prepared 단일 행 DML**: `INSERT / UPDATE / DELETE` 단건 변이 쿼리.
   - **`ExecutePreparedSelectPlan` 실행 시의 런타임 오버헤드**: 파싱/플래닝은 재사용하지만, 실행 시마다 `prep.Plan.Clone()`, `vars := make(map[string]any)` 할당, 그리고 Volcano 반복자 트리 생성·실행(`s.runVolcanoPlan`) 비용이 매 호출마다 발생함.

### 1.2 `v1.99.0` 연기 사유 및 단계적 접근 원칙
- **작업 규모**: 현재 `pkg/proc/bytecode.go`에는 `OpOpenRead`, `OpSeekEQ`, `OpSeekGE`, `OpColumn` 같은 저수준 B-Tree 커서/오프셋 직독 옵코드가 부재하며, 이를 신설하고 `[]storage.Value` 슬롯 기반 0-Alloc 바인딩·결과 버퍼까지 연결해야 하는 **중~대규모 아키텍처 작업**임.
- **DML 정합성 리스크**: 특히 `INSERT / UPDATE / DELETE`를 VDBE로 직결하려면 세컨더리 인덱스 동기화, `UNIQUE`/`CHECK`/`FK` 제약조건, 트리거, `RETURNING`/`OUTPUT`, OCC/MVCC 충돌 처리까지 기존 `sqlexec_dml.go`와 100% 동일하게 보장해야 하므로 유지보수 이중화 부담이 큼.
- **단계적 권장 경로 (추후 착수 시)**:
  1. **1단계 (가성비 우선)**: VDBE 직결 전에 `ExecutePreparedSelectPlan`에서 `prep.Plan.Clone()` 제거 및 `map[string]any` 파라미터를 슬롯 슬라이스로 대체.
  2. **2단계 (읽기 전용 VDBE 직결)**: 정합성 리스크가 적은 **Prepared 인덱스 범위 스캔 `SELECT`**부터 저수준 커서 옵코드로 전환하고, DML 직결은 필요 시 후속 검토.

### 1.3 "골든 스윗스팟 (Golden Sweet Spot)" 원칙: 복잡성의 함정 배제
SQLite는 20년에 걸쳐 조인, 서브쿼리, 윈도우 함수까지 100% VDBE 바이트코드로 컴파일하는 길을 걸었으나, 이는 컴파일러 코드가 수만 줄로 비대해지는 부작용을 낳았습니다.  
LionSQL은 `[RULE:RadicalKISS]` 원칙에 따라 **"가장 트래픽이 많은 핫패스 80%만 VDBE로 보내고, 복잡한 다중 조인은 기존 Volcano 반복자에 남기는 파레토 최적화"**를 채택합니다.

```mermaid
flowchart TD
    Query[유입 쿼리] --> Classifier{핫패스 분류기}
    
    subgraph VDBE_GoldenSweetSpot ["VDBE 가상머신 직결 (전체 호출 횟수의 90~95%)"]
        Classifier --"1. PK / Unique 포인트 룩업"--> VDBE[VDBE 바이트코드 컴파일러]
        Classifier --"2. 인덱스 범위 탐색 (Seek & Range)"--> VDBE
        Classifier --"3. 단일 행 기본 DML (INSERT/UPDATE/DELETE)"--> VDBE
        Classifier --"4. T-SQL 저장 프로시저 및 제어문"--> VDBE
        VDBE --> VDBE_Loop["단일 switch 루프 / 0-Alloc 레지스터"]
        VDBE_Loop --> HyperFast["지연 시간 300ns / 제로 GC / 300k+ TPS"]
    end
    
    subgraph Volcano_Engine ["기존 Volcano 반복자 유지 (트래픽의 5~10%)"]
        Classifier --"다중 조인 (Hash/Merge Join)"--> Volcano[Volcano 실행기]
        Classifier --"서브쿼리 / 윈도우 함수 / 집계"--> Volcano
        Volcano --> Safe["유지보수 용이 / 손쉬운 디버깅"]
    end
```

---

## 2. VDBE 영토 vs Volcano 영토 경계 명세

### 2.1 🟢 VDBE로 전면 직결하는 4대 핫패스 (High ROI)
1. **단일 테이블 포인트 룩업 (Point Lookup)**:
   - `SELECT col1, col2 FROM table WHERE pk = ?`
   - `SELECT * FROM table WHERE unique_key = ?`
2. **단일 테이블 인덱스 범위 탐색 (Index Seek & Range Scan)**:
   - `SELECT id, name FROM table WHERE created_at >= ? ORDER BY id LIMIT 20`
3. **단일 테이블 기본 DML (Point Mutations)**:
   - `INSERT INTO table (cols...) VALUES (...)`
   - `UPDATE table SET col = ? WHERE pk = ?`
   - `DELETE FROM table WHERE pk = ?`
4. **저장 프로시저 내부의 변수 계산, 분기(`IF`), 반복(`WHILE`), 커서 순회** (기존 지원 유지)

### 2.2 🛑 Volcano 반복자에 남겨두는 영역 (Keep It Simple)
1. **다중 테이블 조인 (Multi-Table Hash Join, Merge Join)**
2. **복합 윈도우 함수 (`OVER (PARTITION BY ... ROWS BETWEEN ...)` )**
3. **상관 서브쿼리 (Correlated Subquery) 및 재귀 CTE**

---

## 3. 핵심 아키텍처 및 세부 설계

### 3.1 `BoundAST` ➔ VDBE 레지스터 $O(1)$ 직결 컴파일러 (`pkg/proc/compiler_hotpath.go`)
- 1.0에서 구축된 `BoundAST`는 이미 컬럼명을 정수 인덱스(`Slot: 0, 1, ...`)로 매핑해 두었습니다.
- VDBE 컴파일러는 AST 순회 없이 정수 슬롯을 VDBE 레지스터 오프셋으로 1:1 치환합니다.
- **필수 VDBE 옵코드 8종**:
  - `OpOpenRead [cur, tbl_id]`: 테이블/인덱스 B-Tree 커서 획득.
  - `OpSeekEQ [cur, key_reg, jump_addr]`: 기본키/유니크 인덱스 즉시 시크 ($O(\log N)$).
  - `OpSeekGE [cur, key_reg, jump_addr]`: 범위 스캔 시작 위치 정렬.
  - `OpColumn [cur, col_slot, dst_reg]`: B-Tree 튜플의 물리 오프셋에서 값을 레지스터로 복사 (0-Alloc).
  - `OpResultRow [start_reg, num_cols]`: 와이어 버퍼(TDS/PGWire)로 행 직렬화 스트리밍.
  - `OpRowInsert [tbl_id, data_reg]`: In-Memory OCC / WiredTiger B-Tree 삽입.
  - `OpRowUpdate [cur, data_reg]`: 현재 커서 위치의 레코드 갱신.
  - `OpRowDelete [cur]`: 현재 커서 위치 레코드 삭제.

### 3.2 쿼리 플랜 캐시(Plan Cache)의 $O(1)$ 불변 바이트코드 재사용
- **v1.1.0 적용 대상 (Strict OLTP Hot-Path)**:
  - **명시적 매개변수화 쿼리 (Explicit Parameterized Queries)**: `PREPARE / EXECUTE`, PGWire Extended Query (`$1, $2`), TDS `sp_executesql / sp_prepare` (`@p1, @p2`).
  - **저장 프로시저 (Stored Procedures)**: `EXEC sp_name @arg1 = $1`의 사전 컴파일 바이트코드.
- **실행 흐름 ($O(1)$ 직결)**:
  1. 명시적 파라미터화 쿼리 또는 프로시저 식별 시 SQL 파싱과 플래닝을 완전히 건너뜀 (0ns).
  2. 사전 컴파일된 불변 바이트코드 슬라이스(`[]Instruction`)를 캐시에서 획득.
  3. 파라미터 레지스터(`f.registers[param_reg]`)에 바인딩 값만 할당.
  4. VDBE 실행 루프 직결.
- **장기 유예 방침 (Ad-hoc 쿼리 지문 자동 정규화 `ARCH-PLAN-CACHE-PARAMETERIZATION-1`)**:
  - 날것의 애드혹 쿼리(`WHERE id = 100`, `WHERE id = 200`)를 엔진이 가로채서 쿼리 지문으로 자동 치환(Simple Parameterization)하는 기능은 전역 캐시 락 경합, 파라미터 스니핑(Parameter Sniffing) 부작용 방지 및 `[RULE:RadicalKISS]` 준수를 위해 **`v1.99.0` (P3) 장기 후보군으로 유예**함.
  - v1.x 계열에서는 앱/드라이버의 표준적 매개변수화 쿼리와 저장 프로시저에만 집중하여 초경량성과 300,000+ TPS 포화를 달성함.

---

## 4. 성능 목표 및 KPI

| 지표 | 현재 (Volcano 인터프리터) | To-Be (VDBE 핫패스 직결) | 개선폭 |
| :--- | :---: | :---: | :---: |
| **PK 포인트 룩업 지연 (Latency)** | 1.2µs ~ 2.0µs | **250ns ~ 400ns** | **4~5배 단축** (서브마이크로초) |
| **단일 행 INSERT / UPDATE 지연** | 3.5µs ~ 5.0µs | **800ns ~ 1.2µs** | **3~4배 단축** |
| **핫패스 실행 시 힙 할당 (Alloc/op)** | 350 B ~ 600 B / 8~12 allocs | **0 B / 0 allocs** (`sync.Pool`) | **완전한 제로-GC (100% 제거)** |
| **단일 노드 OLTP 포화 처리량** | 146,000 ~ 218,000 TPS | **300,000+ TPS** | **+50% 이상 도약** |

---

## 5. 단계별 실행 로드맵 (v1.99.0 Roadmap)

```mermaid
flowchart LR
    P1["Phase 1<br/>BoundAST ➔ VDBE 컴파일러"] --> P2["Phase 2<br/>단일 테이블 인덱스 시크 옵코드"]
    P2 --> P3["Phase 3<br/>단일 행 DML 핫패스 직결"]
    P3 --> P4["Phase 4<br/>플랜 캐시 불변 바이트코드 재사용"]
```

- **Phase 1: `BoundSelectStmt` ➔ VDBE 바이트코드 컴파일러 구축**
  - 단일 테이블 `WHERE pk = ?` 및 `WHERE pk IN (?, ?)` 패턴을 VDBE 바이트코드로 방출하는 경량 변환기 구현.
- **Phase 2: 인덱스 시크 및 0-Alloc 레지스터 디코딩 안착**
  - `OpSeekEQ`, `OpSeekGE` 옵코드 최적화 및 `sync.Pool` 레지스터 풀링 연동.
- **Phase 3: 단일 행 DML 핫패스(`INSERT / UPDATE pk / DELETE pk`) VDBE 직결**
  - 고빈도 갱신 쿼리를 VDBE 단일 루프 안에서 트랜잭션 워크스페이스에 즉시 반영.
- **Phase 4: 플랜 캐시 $O(1)$ 재사용 및 마이크로벤치마크 검증**
  - `cmd/bench` 및 TPC-C 포인트 룩업에서 300,000+ TPS 및 0-Alloc 계측 통과.
