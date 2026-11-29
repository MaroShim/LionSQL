# 전체 코드베이스 모듈화 리팩토링 종합 마스터 플랜 (`FULL_CODEBASE_MODULAR_REFACTORING_PLAN.ko.md`)

- **작성일**: 2026-11-29
- **상태**: FROZEN (Post-1.0 이관 및 1.0 출시 전 동결)
- **마일스톤**: `Post-1.0`
- **태스크 ID**: `REFAC-CODEBASE-MODULAR-ARCHITECTURE-1` (Priority: P2)
- **소속 도메인**: `Architecture` / `Engine` / `Refactoring`

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:ModularAbstraction]`: 패턴이나 도메인 개념이 2곳 이상 나타나면 단일 책임의 표준 모듈로 분리 (Rule of Two).
> - `[RULE:ModularInterface]`: 백엔드 엔진과 실행기를 엄격한 인터페이스 계약 뒤로 격리 (`[RULE:ModularInterface]`).
> - `[RULE:RadicalKISS]`: 불필요한 레이어와 산발적 방어 코드를 걷어내는 Deletion-First 리팩토링.
> - `[RULE:PipelineVerification]`: Build ➔ Test (-race 100% PASS) ➔ Commit (Zero Emoji) 엄수.

---

## 1. 개요 및 배경 (Background & Objectives)

LionSQL은 단일 정적 바이너리 엔진으로서 높은 성능과 풍부한 T-SQL 호환성을 달성했습니다.
그러나 빠른 기능 확장 과정에서 일부 핵심 패키지에 책임이 과도하게 집중되거나, 도메인 명칭과 실제 역할이 불일치하는 구조적 부채가 누적되었습니다:

1. **`pkg/proc`의 이중 정체성**:
   - 패키지명은 Stored Procedure(`proc`)이지만, 실제로는 SQL 문법 AST와 표현식 트리(`proc.Expr`)가 들어 있어 모든 상위 모듈(`planner`, `execution`, `catalog`, `engine`)이 순수 AST 참조를 위해 `proc`을 import함.
   - `proc/runtime`이 `execution`을 참조하고, `execution`이 `proc`을 참조하는 개념적 상호의존 계층 왜곡 발생.
2. **`Coordinator` God Object (32,800라인 단일 구조체)**:
   - 25개 파일에 걸친 수많은 메서드가 단 하나의 `Coordinator` 구조체에 집중되어 세션 관리, DDL 변환, DML 실행, 로깅, 메트릭이 한 덩어리로 결합됨.
3. **`ClientSession`의 비대화**:
   - 트랜잭션 옵션(`tx.Manager`)과 시스템 레지스터(`sysRegs`) 분리 후에도 임시 테이블, 커서, 보안 컨텍스트 등이 단일 구조체에 혼재.
4. **타입 타워(Type Tower) 3중화와 `map[string]any` 논의**:
   - 스토리지 ➔ 엔진 ➔ 와이어 간 변환의 오버헤드가 제기되었으나, 일반 OLTP 실익은 3% 미만이고 대량 조회의 경우 이미 `Values` 및 32KB 청크 스트리밍으로 해결되어 API 파괴를 동반하는 전면 재작성은 기각(Spec-Out).
5. **다단계 유효성 검증 분산과 BoundAST 논의**:
   - 다운스트림의 방어적 검사 제거를 위한 전면 BoundAST 도입이 검토되었으나, 핫패스 슬롯 가속 완료 및 15줄 국소 캐싱(`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`)으로 충분하여 과도한 전면 재작성은 기각(Spec-Out).

---

## 2. 5대 리팩토링 과제 상세 검토 (Phase Deep-Dive)

```
+---------------------------------------------------------------------------------------+
|                                전체 모듈화 로드맵                                     |
|                                                                                       |
|  [Phase 1: 동결] pkg/ast 분리             ---> [Post-1.0 이관] 1.0 안정성 우선 코드 동결|
|  [Phase 2: 동결] ClientSession 서브시스템  ---> [Post-1.0 이관] 1.0 안정성 우선 코드 동결|
|  [Phase 3: 동결] Coordinator 점진적 분해   ---> [Post-1.0 이관] 1.0 안정성 우선 코드 동결|
|  [Phase 4: 기각] BoundAST 전면 직결        ---> [Spec-Out] 기구현 핫패스 중복 & 고위험|
|  [Phase 5: 기각] Positional TupleStream    ---> [Spec-Out] 공수 대비 실익 미미 & API 파괴|
+---------------------------------------------------------------------------------------+
```

---

### Phase 1: `pkg/ast` 신설 및 `pkg/proc`에서 AST/Expression 분리

- **내용**:
  - `pkg/proc/ast.go`, `pkg/proc/expr.go`, `pkg/proc/eval.go`를 신규 패키지 `pkg/ast`로 추출.
  - `pkg/proc`는 순수하게 T-SQL 바이트코드 컴파일러(`compiler.go`), 명령어 셋(`bytecode.go`), VDBE 가상머신(`runtime/vm.go`)만 전담하도록 정제.
  - `planner`, `execution`, `catalog`는 오직 `pkg/ast`만 참조하도록 마이그레이션.
- **장점 (Pros)**:
  - **도메인 명확성**: SQL 구문 트리(AST)와 프로시저 런타임 VM의 완벽한 분리.
  - **패키지 의존성 계층 정상화**: `execution -> ast`, `proc/runtime -> execution`, `planner -> ast`로 완벽한 단방향 DAG(비순환 그래프) 달성.
  - **안전성**: 로직 변경이 없는 순수 파일/타입 이동(Move & Alias)이므로 버그 발생 리스크가 0에 수렴.
- **단점 및 비용 (Cons)**:
  - `proc.Expr` 참조가 코드베이스 전반(약 60~80개 파일)에 걸쳐 있으므로 변경 파일 수가 많음 (기계적 일괄 치환 필요).
- **판정 및 권고**: **[MUST-HAVE / 최우선 필수 과제]**
  - 다른 모듈을 건드리기 전 가장 먼저 해야 하는 "기초 골조 공사".

---

### Phase 2: `ClientSession` 서브시스템 캡슐화

- **내용**:
  - `ClientSession` 내부의 잔여 상태들을 기능별 서브 매니저로 묶음:
    1. `TempObjectManager`: `#temp` 테이블, `@table_var`, Ephemeral CTE의 수명주기 및 드레인(`Drain()`) 관리.
    2. `CursorManager`: `Cursors map[string]*SessionCursor`와 OPEN/FETCH/CLOSE/RESET 수명주기 전담.
    3. `SecurityContext`: `User`, `OriginalUser`, `ImpersonationStack`을 불변 구조체로 캡슐화.
- **장점 (Pros)**:
  - **높은 ROI와 안전성**: 변경 영향 범위가 `session.go`, `sqlexec_cursor.go`, `query_utils.go` 등 5~8개 파일로 극히 제한적.
  - **세션 풀 오염 방어**: 커서 및 임시 객체 누수를 서브 매니저의 `Reset()` 메서드 하나로 원자적 정리 가능.
  - **세션 락 경합 감소**: 커서나 임시 테이블 조작 시 세션 전체 뮤텍스(`cs.Mu`) 대신 서브시스템 락을 사용할 수 있는 확장성 확보.
- **단점 및 비용 (Cons)**:
  - 아키텍처적 임팩트가 Phase 1이나 Phase 3에 비해 상대적으로 국소적임.
- **판정 및 권고**: **[MUST-HAVE / 필수 과제 2위]**
  - 오늘 수행한 트랜잭션/시스템 레지스터 리팩토링의 직접적인 완결편. 공수 대비 품질 개선 효과가 매우 큼.

---

### Phase 3: `Coordinator` God Object 점진적 분해

- **내용**:
  - 3.2만 라인의 `Coordinator`에서 독립 가능한 서브시스템을 순차 분리:
    1. `SessionManager`: 세션 맵(`sessions map`), 유휴 세션 수거 루프(`idleSessionReapLoop`), 세션 풀을 독립 구조체로 분리.
    2. `DDLExecutor`: `sqlexec_ddl.go`(2,147라인)의 스키마 변경, 테이블/인덱스 생성 로직을 독립 분리.
    3. `Coordinator`는 쿼리 라우팅 및 인터셉트 오케스트레이션만 담당하는 얇은 퍼사드(Facade)로 축소.
- **장점 (Pros)**:
  - 모듈별 단일 책임(SRP) 확립 및 단위 테스트 작성 용이.
  - DDL 실행기와 세션 관리자의 독립적인 모의 객체(Mock) 테스트 가능.
- **단점 및 비용 (Cons)**:
  - `Coordinator`의 필드들(`engine`, `catalog`, `executor`)을 메서드 간에 서로 주고받는 상호 결합이 깊어, 인터페이스 설계가 정교하지 않으면 오히려 브릿지 코드가 증가할 위험.
- **판정 및 권고**: **[RECOMMENDED / 점진적 실행]**
  - 한 번에 대수술하지 않고, **`SessionManager` 분리 ➔ `DDLExecutor` 분리** 순으로 단계별 적용 권장.

---

### Phase 4: `BoundAST` 전면 직결 및 다운스트림 ad-hoc if 문 전면 제거 — [SPEC-OUT / 영구 기각]

- **내용**:
  - `pkg/planner`에 `BoundAST` 전용 연산자 트리를 도입하여 Volcano 엔진 전체를 BoundAST 전용 인터페이스로 교체하고, `execution` 및 `engine/sqlexec_*`에서 산발적인 런타임 유효성 검사 분기문들을 전면 삭제하려는 시도.
- **판정**: **영구 기각 (Spec-Out, `[RULE:RadicalKISS]` 준수)**
- **기각 사유 (이전 논의 결론 반영)**:
  1. **핵심 핫패스 이미 해결 완료**: 핵심 3대 연산자(`HashJoin`, `Aggregate`, `Sort`)는 이미 `Open()` 시점의 `resolveColIndex`를 통해 $O(1)$ 정수 슬롯(`GetIdx`)으로 가동 중이며, 잔여 연산자(`ProjectIterator`, `WindowIterator`) 역시 단 15줄의 `Open()` 슬롯 사전 캐싱(`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`)으로 Volcano 내 문자열 맵 검색이 사실상 100% 소멸됩니다.
  2. **시맨틱 게이트키퍼 이미 안착 완료**: 이미 `ARCH-SEMANTIC-VALIDATOR-GATEKEEPER-1`으로 1.0-GA 수준의 엄격한 SQL 표준 Fail-Closed 시맨틱 차단이 플래너 진입 단계에서 완벽히 작동 중입니다.
  3. **과도한 오버엔지니어링 및 회귀 위험**: 수천 줄의 Volcano 연산자 인터페이스를 BoundAST에 결합하도록 전면 재작성하고 다운스트림의 방어적 코드들을 억지로 지우는 것은, 복잡도를 폭증시키고 T-SQL 특유의 방언/서브쿼리 호환성을 깨뜨릴 위험(High Risk) 대비 실익이 극히 미미합니다.
- **결론**: **진행하지 않음 (Spec-Out으로 배제 확정)**. 국소 연산자 15줄 캐싱(`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`)으로 대체 완료.

---

### Phase 5: Positional `TupleStream` 도입으로 `map[string]any` 힙 할당 제거 — [SPEC-OUT / 영구 기각]

- **내용**:
  - `QueryResult.Rows []map[string]any`를 전면 폐기하고, 순서 기반 `[]storage.Value` 슬라이스 또는 Arena 청크 기반의 `TupleStream`으로 엔진-와이어 계층을 직결하려는 시도.
- **판정**: **영구 기각 (Spec-Out, `[RULE:RadicalKISS]` 준수)**
- **기각 사유 (공수 대비 실익 미미 및 파괴적 변경 위험)**:
  1. **극히 미미한 ROI (일반 OLTP 실익 3% 미만)**:
     - 1~수 행 단위의 정형 OLTP 쿼리에서 트랜잭션 지연시간의 95% 이상은 TCP 네트워크 소켓 I/O, CGO B-Tree 탐색, WAL fsync 디스크 쓰기, OCC 버전 충돌 검증이 차지합니다.
     - `map[string]any` 맵 생성 및 인터페이스 박싱 오버헤드는 50~100ns에 불과하여, 전체 트랜잭션 응답시간 대비 개선율은 3% 미만으로 체감 효과가 사실상 없습니다.
  2. **대량 조회 이득은 이미 회수 완료**:
     - 1만~10만 행 대량 스캔/조회 시의 GC 압박 완화는 이미 `QueryResult.Values [][]any`와 와이어 계층(`writePgDataRows`, `streamQueryRows`)의 32KB 버퍼 풀 청크 스트리밍을 통해 충분히 회수된 상태입니다.
  3. **코드베이스 전반의 파괴적 호환성 훼손 (Extreme Breaking Changes)**:
     - Web Studio(REST API JSON 응답), CLI 드라이버, 클라이언트 SDK, 수백 개에 달하는 E2E 및 단위 테스트가 `QueryResult.Rows []map[string]any` 인터페이스를 전제로 구축되어 있습니다.
     - 이를 순서 기반 Positional Tuple로 강제 전환할 경우, 막대한 수정 공수와 광범위한 회귀 버그 발생 위험을 초래합니다.
  4. **Radical KISS 원칙 준수**:
     - 실질적인 처리량 이득이 미미한 상황에서 인터페이스 계약을 파괴하는 거대 공사를 벌이는 것은 전형적인 성급한 최적화(Premature Optimization)이자 오버엔지니어링입니다.
- **결론**: **진행하지 않음 (Spec-Out으로 배제 확정)**. 백로그 `ARCH-UNIFIED-TUPLE-PROTOCOL-1`도 영구 기각(SPEC_OUT) 처리.

---

## 3. 종합 판정 및 릴리스 전략 (Final Milestone & Status)

### 3.1 5대 과제 최종 처분 결과

| Phase | 대상 과제 | 최종 상태 | 사유 및 조치 |
| :---: | :--- | :---: | :--- |
| **Phase 1** | **`pkg/ast` 신설 및 분리** | **[Post-1.0 이관 / 동결]** | 118개 파일에 걸친 코드 변동(Churn) 회피. 1.0 안정성 우선 코드 동결. |
| **Phase 2** | **`ClientSession` 서브시스템화** | **[Post-1.0 이관 / 동결]** | 80여 개 호출부 변경 회피. 핵심 `tx.Manager`/`sysRegs`는 이미 완료되어 잔여 부분 동결. |
| **Phase 3** | **`Coordinator` 점진적 분해** | **[Post-1.0 이관 / 동결]** | 3.2만 라인 대형 구조체 분해는 Post-1.0 아키텍처 정비 스프린트에서 단계별 진행. |
| **Phase 4** | **`BoundAST` 전면 직결** | **[SPEC-OUT / 영구 기각]** | 기존 핫패스 슬롯 가속 완료 및 15줄 국소 캐싱(`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`)으로 충분. |
| **Phase 5** | **Positional `TupleStream`** | **[SPEC-OUT / 영구 기각]** | 일반 OLTP 실익 미미(<3%), 대량 조회 청크 스트리밍 이미 회수, API 파괴 위험 방지. |

### 3.2 1.0 출시 전 동결 (Frozen) 및 Post-1.0 이관 사유

1. **1.0 직전 코드 변동(Code Churn) 최소화**: 1.0-GA 릴리스의 최우선 가치는 안정성과 회귀 버그 제로입니다. 100여 개 파일에 걸친 대규모 패키지 분리 및 메서드 치환은 릴리스 블로커를 유발할 수 있습니다.
2. **동작 중인 정상 코드의 미화 작업**: 현재 컴파일, 1,000여 개 테스트, race detector가 100% 무결점으로 통과 중이며 런타임 결함이나 병목이 없습니다.
3. **위험 부위는 이미 수술 완료**: 가장 위험했던 트랜잭션 수명주기(`tx.Manager`)와 시스템 레지스터(`sysRegs`)는 오늘 이미 First-Class로 독립 완료되었습니다.
4. **독립 바이너리 특성**: LionSQL은 라이브러리가 아니므로 외부 Go 패키지 하위 호환성 제약이 없으며, Post-1.0(v1.1 등)에서 내부 패키지를 개편해도 사용자에게 영향이 0입니다.

---

## 4. 검증 및 롤아웃 계획 (Post-1.0 실행 시 기준)

1. **Phase 1 실행 시**:
   - `git mv` 및 신규 패키지 `pkg/ast` 생성.
   - 하위 호환성을 위해 `pkg/proc/ast.go`에 `type Expr = ast.Expr` 타입 별칭(Type Alias)을 일시 유지하면서 점진 치환하여 빌드 브레이크 방지.
2. **Phase 2 실행 시**:
   - `session_objects_lifecycle_test.go` 및 커서/임시테이블 테스트 전수 통과 확인.
3. **파이프라인 통과 검증**:
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race ./...` (전체 패키지 100% PASS)

---

## 5. Phase 1~3 적용 시 성능 저하 가능성 분석 (Performance Impact Analysis)

### 5.1 Phase 1 (`pkg/ast` 분리) 성능 영향: 0% (완전 무영향)
- **근거**: Go 컴파일러는 패키지 경계와 무관하게 모든 함수와 구조체를 정적으로 링크(Static Linking)합니다.
- 패키지 디렉토리가 `pkg/proc`에서 `pkg/ast`로 바뀌는 것은 컴파일 시점의 심볼 네임스페이스 변경일 뿐이며, 런타임 간접 호출(Indirection)이나 힙 할당을 전혀 추가하지 않습니다.
- `ast.Expr` 인터페이스의 vtable 룩업 비용 및 메서드 디스패치(`Eval`) 오버헤드는 기존과 비트 단위로 100% 동일합니다.

### 5.2 Phase 2 (`ClientSession` 서브시스템화) 성능 영향: 주의 설계 시 0%, 부주의 시 미세 저하 가능
- **잠재적 성능 저하 요인 (안티패턴 경계)**:
  1. **추가 포인터 간접 참조(Pointer Indirection) & L1 캐시 미스**: 서브 매니저를 힙 포인터(`*CursorManager`)로 분리하면 필드 접근 시 역참조 1회가 추가되어 캐시 미스가 발생할 수 있습니다.
     - **방지책**: `ClientSession` 구조체 내부에 값 임베딩(`cursorMgr CursorManager`) 형태로 포함하여 기존과 동일한 단일 연속 메모리 레이아웃을 유지합니다.
  2. **게터/세터 함수 호출 오버헤드**: 단순 래핑 메서드가 인라이닝 임계값을 초과하면 함수 프레임 생성(2~5ns) 비용이 발생합니다.
     - **방지책**: 단순 필드 접근은 인라이닝이 보장되는 초경량 인라인 메서드로 구성합니다.
  3. **이중 락(Double Locking) 오버헤드**: `cs.Mu`와 `subMgr.mu`를 중복 획득할 경우 CAS 연산 비용이 추가되고 락 경합이 증가합니다.
     - **방지책**: 세션 레벨의 락 계층을 단일화하거나 세분화된 영역만 독립 락으로 보호합니다.

### 5.3 Phase 3 (`Coordinator` 점진적 분해) 성능 영향: DDL 0%, 핫패스 주의 필요
- **DDL 경로**: DDL은 초당 수 회 미만의 메타데이터/카탈로그 I/O 작업이므로 성능 영향이 0%입니다.
- **세션 획득 및 쿼리 라우팅 핫패스**:
  - 만약 `Coordinator`와 `SessionManager` 간을 Go 인터페이스(`interface`)로 분리하면 동적 디스패치(`itab` 룩업: 1~2ns) 및 이스케이프 분석 실패로 인한 힙 할당이 생길 수 있습니다.
  - 따라서 핫패스 컴포넌트 간에는 인터페이스가 아닌 **구체 타입 포인터(Concrete Pointer)**로 결합하여 인라이닝 최적화를 온전히 유지해야 성능 저하가 없습니다.
